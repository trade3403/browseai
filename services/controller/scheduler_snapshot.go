package main

import (
	"context"
	"database/sql"
	"errors"
)

// The scheduler snapshot is internal metadata, not a public cross-tenant
// listing. Priorities are currently neutral; persisted priority is future
// work. The existing planner validates the complete bounded result.
func (s schedulerStore) snapshot(ctx context.Context) ([]schedulerEntry, error) {
	return schedulerTx(ctx, s, readSchedulerSnapshot)
}

func readSchedulerSnapshot(ctx context.Context, tx *sql.Tx) ([]schedulerEntry, error) {
	rows, err := tx.QueryContext(ctx, "SELECT * FROM browseai.read_scheduler_snapshot()")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]schedulerEntry, 0)
	for rows.Next() {
		var e schedulerEntry
		err := rows.Scan(&e.TenantID, &e.Task.ID, &e.Task.ProjectID, &e.Task.State, &e.Task.Suspended,
			&e.Task.Revision, &e.Task.Stage, &e.Task.Count, &e.Task.Repairs, &e.Task.Max, &e.Task.CodeSHA,
			&e.Branch.repositoryID, &e.Branch.branch, &e.LeaseHeld, &e.Eligible, &e.EnqueuedAt)
		if err != nil {
			return nil, err
		}
		if len(out) >= maxSchedulerSnapshot {
			return nil, errResourceInvalid
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if _, err := planSchedulerCandidates(out, defaultSchedulerSlots); err != nil {
		return nil, err
	}
	return out, nil
}

type schedulerObservation struct {
	Outcome string
	Fence   int64
}

// A missing or ambiguous result is not proof that a previous transaction
// failed. Do not use it to authorize a new reservation or a send.
func (s schedulerStore) inspectReservation(ctx context.Context, c schedulerCandidate) (schedulerObservation, error) {
	if !validSchedulerTask(c.TenantID, c.TaskID, c.Revision) || !resourceUUID.MatchString(c.ProjectID) ||
		c.Branch.repositoryID <= 0 || c.Branch.branch == "" || len(c.Branch.branch) > 255 {
		return schedulerObservation{}, errResourceInvalid
	}
	return schedulerTx(ctx, s, func(ctx context.Context, tx *sql.Tx) (schedulerObservation, error) {
		rows, err := tx.QueryContext(ctx, "SELECT outcome,fence FROM browseai.inspect_scheduler_reservation($1,$2,$3,$4,$5,$6)",
			c.TenantID, c.TaskID, c.ProjectID, int64(c.Revision), c.Branch.repositoryID, c.Branch.branch)
		if err != nil {
			return schedulerObservation{}, err
		}
		defer rows.Close()
		if !rows.Next() {
			if err := rows.Err(); err != nil {
				return schedulerObservation{}, err
			}
			return schedulerObservation{Outcome: "unknown"}, nil
		}
		var o schedulerObservation
		if err := rows.Scan(&o.Outcome, &o.Fence); err != nil {
			return schedulerObservation{}, err
		}
		if rows.Next() || o.Fence <= 0 || (o.Outcome != "held" && o.Outcome != "expired" && o.Outcome != "cancelled") {
			return schedulerObservation{}, errors.New("ambiguous scheduler observation")
		}
		if err := rows.Err(); err != nil {
			return schedulerObservation{}, err
		}
		return o, nil
	})
}
