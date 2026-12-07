package main

import (
	"context"
	"database/sql"
	"time"
)

type schedulerCycleResult struct {
	Reserved []schedulerReservation
	Renewed  int
}

type schedulerRenewal struct {
	tenant   string
	task     string
	revision uint64
	fence    int64
	deadline time.Time
}

// One bounded transaction, no automatic dispatch or state advancement.
// All operations are serialized by the database, and an ambiguous commit
// returns no success claim. A caller must reconcile rather than retry.
func (s schedulerStore) cycle(ctx context.Context) (schedulerCycleResult, error) {
	return schedulerTx(ctx, s, func(ctx context.Context, tx *sql.Tx) (schedulerCycleResult, error) {
		var result schedulerCycleResult
		rows, err := tx.QueryContext(ctx, "SELECT * FROM browseai.read_scheduler_cycle_renewals()")
		if err != nil {
			return result, err
		}
		defer rows.Close()
		var due []schedulerRenewal
		for rows.Next() {
			var r schedulerRenewal
			if err := rows.Scan(&r.tenant, &r.task, &r.revision, &r.fence, &r.deadline); err != nil {
				return result, err
			}
			if len(due) >= 32 || !validSchedulerTask(r.tenant, r.task, r.revision) || r.fence <= 0 || r.deadline.IsZero() {
				return result, errResourceInvalid
			}
			due = append(due, r)
		}
		if err := rows.Err(); err != nil {
			return result, err
		}
		if err := rows.Close(); err != nil {
			return result, err
		}
		entries, err := readSchedulerSnapshot(ctx, tx)
		if err != nil {
			return result, err
		}
		candidates, err := planSchedulerCandidates(entries, defaultSchedulerSlots)
		if err != nil {
			return result, err
		}
		for _, r := range due {
			var deadline sql.NullTime
			if err := tx.QueryRowContext(ctx, "SELECT browseai.renew_scheduler_lease($1,$2,$3,$4,$5)",
				r.tenant, r.task, int64(r.revision), r.fence, r.deadline).Scan(&deadline); err != nil {
				return result, err
			}
			if deadline.Valid {
				result.Renewed++
			}
		}
		for _, c := range candidates {
			var fence sql.NullInt64
			if err := tx.QueryRowContext(ctx, "SELECT browseai.reserve_scheduler_slot($1,$2,$3,$4,$5)",
				c.TenantID, c.TaskID, int64(c.Revision), c.Branch.repositoryID, c.Branch.branch).Scan(&fence); err != nil {
				return result, err
			}
			if fence.Valid {
				if fence.Int64 <= 0 {
					return result, errResourceInvalid
				}
				result.Reserved = append(result.Reserved, schedulerReservation{Candidate: c, Fence: fence.Int64})
			}
		}
		return result, nil
	})
}

// Internal opt-in runner. No production listener invokes it yet. Every
// failure exits the loop; the supervisor must reconcile before restarting.
func runSchedulerCycles(ctx context.Context, interval time.Duration, cycle func(context.Context) (schedulerCycleResult, error)) error {
	if ctx == nil || cycle == nil || interval < time.Second || interval > 10*time.Second {
		return errResourceInvalid
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, err := cycle(ctx); err != nil {
			return err
		}
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}
