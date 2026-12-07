package main

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

var errSchedulerUncertain = errors.New("scheduler transaction outcome unavailable; reconcile before retry")

type schedulerStore struct {
	db *sql.DB
}

type schedulerReservation struct {
	Candidate schedulerCandidate
	Fence     int64
}

// Verify the dedicated role on the very transaction that will mutate
// capacity. Do not let an owner connection or an overprivileged runtime
// substitute for the narrow SQL boundary.
func schedulerRoleReady(ctx context.Context, tx *sql.Tx) error {
	var ok bool
	err := tx.QueryRowContext(ctx, `SELECT current_user='browseai_scheduler' AND session_user=current_user
AND NOT r.rolsuper AND NOT r.rolbypassrls AND NOT r.rolcreaterole AND NOT r.rolcreatedb AND NOT r.rolreplication
AND NOT EXISTS(SELECT 1 FROM pg_catalog.pg_auth_members WHERE member=r.oid)
AND (SELECT count(*) FROM pg_catalog.pg_proc p JOIN pg_catalog.pg_namespace n ON n.oid=p.pronamespace
WHERE n.nspname='browseai' AND p.oid IN (
to_regprocedure('browseai.reserve_scheduler_slot(uuid,uuid,bigint,bigint,text)'),
to_regprocedure('browseai.release_scheduler_wait_slot(uuid,uuid,bigint,bigint,text)'),
to_regprocedure('browseai.cancel_unstarted_scheduler_slot(uuid,uuid,bigint,bigint)'),
to_regprocedure('browseai.reacquire_scheduler_repair_slot(uuid,uuid,bigint,bigint,uuid)'),
to_regprocedure('browseai.reacquire_scheduler_next_slot(uuid,uuid,bigint,bigint,uuid)'),
to_regprocedure('browseai.read_scheduler_snapshot()'),
to_regprocedure('browseai.inspect_scheduler_reservation(uuid,uuid,uuid,bigint,bigint,text)'),
to_regprocedure('browseai.renew_scheduler_lease(uuid,uuid,bigint,bigint,timestamptz)'),
to_regprocedure('browseai.read_scheduler_cycle_renewals()'))
AND has_function_privilege(current_user,p.oid,'EXECUTE'))=9
AND NOT EXISTS(SELECT 1 FROM pg_catalog.pg_proc p JOIN pg_catalog.pg_namespace n ON n.oid=p.pronamespace
WHERE n.nspname='browseai' AND p.oid NOT IN (
to_regprocedure('browseai.reserve_scheduler_slot(uuid,uuid,bigint,bigint,text)'),
to_regprocedure('browseai.release_scheduler_wait_slot(uuid,uuid,bigint,bigint,text)'),
to_regprocedure('browseai.cancel_unstarted_scheduler_slot(uuid,uuid,bigint,bigint)'),
to_regprocedure('browseai.reacquire_scheduler_repair_slot(uuid,uuid,bigint,bigint,uuid)'),
to_regprocedure('browseai.reacquire_scheduler_next_slot(uuid,uuid,bigint,bigint,uuid)'),
to_regprocedure('browseai.read_scheduler_snapshot()'),
to_regprocedure('browseai.inspect_scheduler_reservation(uuid,uuid,uuid,bigint,bigint,text)'),
to_regprocedure('browseai.renew_scheduler_lease(uuid,uuid,bigint,bigint,timestamptz)'),
to_regprocedure('browseai.read_scheduler_cycle_renewals()'))
AND has_function_privilege(current_user,p.oid,'EXECUTE'))
AND NOT EXISTS(SELECT 1 FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace
WHERE n.nspname='browseai' AND c.relkind IN ('r','p','v','m','f')
AND (has_table_privilege(current_user,c.oid,'SELECT,INSERT,UPDATE,DELETE,TRUNCATE,REFERENCES,TRIGGER')
OR has_any_column_privilege(current_user,c.oid,'SELECT,INSERT,UPDATE,REFERENCES')))
FROM pg_catalog.pg_roles r WHERE r.rolname=current_user`).Scan(&ok)
	if err != nil || !ok {
		return errForbidden
	}
	return nil
}

func schedulerTx[T any](ctx context.Context, s schedulerStore, fn func(context.Context, *sql.Tx) (T, error)) (T, error) {
	var zero T
	if ctx == nil || s.db == nil {
		return zero, errResourceInvalid
	}
	if ctx.Err() != nil {
		return zero, errSchedulerUncertain
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return zero, errSchedulerUncertain
	}
	defer tx.Rollback()
	if err := schedulerRoleReady(ctx, tx); err != nil {
		return zero, err
	}
	value, err := fn(ctx, tx)
	if err != nil {
		return zero, errSchedulerUncertain
	}
	if err := tx.Commit(); err != nil {
		return zero, errSchedulerUncertain
	}
	return value, nil
}

func validSchedulerTask(tenant, task string, revision uint64) bool {
	return resourceUUID.MatchString(tenant) && resourceUUID.MatchString(task) && revision < uint64(1<<63-1)
}

func (s schedulerStore) reserve(ctx context.Context, c schedulerCandidate) (int64, error) {
	if !validSchedulerTask(c.TenantID, c.TaskID, c.Revision) || !resourceUUID.MatchString(c.ProjectID) ||
		c.Branch.repositoryID <= 0 || c.Branch.branch == "" || len(c.Branch.branch) > 255 ||
		strings.TrimSpace(c.Branch.branch) != c.Branch.branch {
		return 0, errResourceInvalid
	}
	return schedulerTx(ctx, s, func(ctx context.Context, tx *sql.Tx) (int64, error) {
		var fence sql.NullInt64
		err := tx.QueryRowContext(ctx, "SELECT browseai.reserve_scheduler_slot($1,$2,$3,$4,$5)", c.TenantID, c.TaskID, int64(c.Revision), c.Branch.repositoryID, c.Branch.branch).Scan(&fence)
		if err != nil || (fence.Valid && fence.Int64 <= 0) {
			return 0, errSchedulerUncertain
		}
		return fence.Int64, nil
	})
}

// A zero fence is a known denial, not an error. Return committed successes
// even if a later reservation has unknown outcome; never retry that call
// or continue the batch after uncertainty. The caller must reconcile it.
func (s schedulerStore) reservePlanned(ctx context.Context, entries []schedulerEntry, limit int) ([]schedulerReservation, error) {
	candidates, err := planSchedulerCandidates(entries, limit)
	if err != nil {
		return nil, err
	}
	out := make([]schedulerReservation, 0, len(candidates))
	for _, c := range candidates {
		fence, err := s.reserve(ctx, c)
		if err != nil {
			return out, err
		}
		if fence > 0 {
			out = append(out, schedulerReservation{Candidate: c, Fence: fence})
		}
	}
	return out, nil
}

func (s schedulerStore) releaseWait(ctx context.Context, tenant, task string, revision uint64, fence int64, sha string) (bool, error) {
	if !validSchedulerTask(tenant, task, revision) || revision == 0 || fence <= 0 || !taskSHA.MatchString(sha) {
		return false, errResourceInvalid
	}
	return schedulerTx(ctx, s, func(ctx context.Context, tx *sql.Tx) (bool, error) {
		var ok bool
		err := tx.QueryRowContext(ctx, "SELECT browseai.release_scheduler_wait_slot($1,$2,$3,$4,$5)", tenant, task, int64(revision), fence, sha).Scan(&ok)
		return ok, err
	})
}

func (s schedulerStore) cancelUnstarted(ctx context.Context, tenant, task string, revision uint64, fence int64) (bool, error) {
	if !validSchedulerTask(tenant, task, revision) || fence <= 0 {
		return false, errResourceInvalid
	}
	return schedulerTx(ctx, s, func(ctx context.Context, tx *sql.Tx) (bool, error) {
		var ok bool
		err := tx.QueryRowContext(ctx, "SELECT browseai.cancel_unstarted_scheduler_slot($1,$2,$3,$4)", tenant, task, int64(revision), fence).Scan(&ok)
		return ok, err
	})
}

func (s schedulerStore) reacquireRepair(ctx context.Context, tenant, task string, revision uint64, fence int64, failure string) (bool, error) {
	if !validSchedulerTask(tenant, task, revision) || revision <= 1 || fence <= 0 || !resourceUUID.MatchString(failure) {
		return false, errResourceInvalid
	}
	return schedulerTx(ctx, s, func(ctx context.Context, tx *sql.Tx) (bool, error) {
		var ok bool
		err := tx.QueryRowContext(ctx, "SELECT browseai.reacquire_scheduler_repair_slot($1,$2,$3,$4,$5)", tenant, task, int64(revision), fence, failure).Scan(&ok)
		return ok, err
	})
}

func (s schedulerStore) reacquireNext(ctx context.Context, tenant, task string, revision uint64, fence int64, decision string) (bool, error) {
	if !validSchedulerTask(tenant, task, revision) || revision < 3 || fence <= 0 || !resourceUUID.MatchString(decision) {
		return false, errResourceInvalid
	}
	return schedulerTx(ctx, s, func(ctx context.Context, tx *sql.Tx) (bool, error) {
		var ok bool
		err := tx.QueryRowContext(ctx, "SELECT browseai.reacquire_scheduler_next_slot($1,$2,$3,$4,$5)", tenant, task, int64(revision), fence, decision).Scan(&ok)
		return ok, err
	})
}

// Renew only an exact observed deadline; a zero time is a known denial.
// Unknown transaction outcomes still require reconciliation, never retries.
func (s schedulerStore) renew(ctx context.Context, tenant, task string, revision uint64, fence int64, expected time.Time) (time.Time, error) {
	if !validSchedulerTask(tenant, task, revision) || fence <= 0 || expected.IsZero() {
		return time.Time{}, errResourceInvalid
	}
	return schedulerTx(ctx, s, func(ctx context.Context, tx *sql.Tx) (time.Time, error) {
		var deadline sql.NullTime
		err := tx.QueryRowContext(ctx, "SELECT browseai.renew_scheduler_lease($1,$2,$3,$4,$5)", tenant, task, int64(revision), fence, expected).Scan(&deadline)
		return deadline.Time, err
	})
}
