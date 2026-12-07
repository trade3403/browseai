package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"
)

func TestSchedulerStoreInvalid(t *testing.T) {
	ctx := context.Background()
	s := schedulerStore{}
	if _, err := s.reserve(ctx, schedulerCandidate{}); !errors.Is(err, errResourceInvalid) {
		t.Fatal("invalid candidate accepted", err)
	}
	if _, err := s.reservePlanned(ctx, nil, 0); !errors.Is(err, errResourceInvalid) {
		t.Fatal("invalid plan accepted", err)
	}
	if _, err := s.releaseWait(ctx, "", "", 0, 0, ""); !errors.Is(err, errResourceInvalid) {
		t.Fatal("invalid release accepted", err)
	}
	if _, err := s.cancelUnstarted(ctx, "", "", 0, 0); !errors.Is(err, errResourceInvalid) {
		t.Fatal("invalid cancellation accepted", err)
	}
	if _, err := s.reacquireRepair(ctx, "", "", 0, 0, ""); !errors.Is(err, errResourceInvalid) {
		t.Fatal("invalid repair accepted", err)
	}
	if _, err := s.reacquireNext(ctx, "", "", 0, 0, ""); !errors.Is(err, errResourceInvalid) {
		t.Fatal("invalid next-stage request accepted", err)
	}
}

func TestPostgresSchedulerStoreIntegration(t *testing.T) {
	ownerDSN := os.Getenv("BROWSEAI_TEST_OWNER_DSN")
	if ownerDSN == "" {
		t.Skip("requires PostgreSQL test fixture")
	}
	workerDSN := os.Getenv("BROWSEAI_TEST_SCHEDULER_DSN")
	if workerDSN == "" {
		t.Fatal("missing scheduler test DSN")
	}
	owner, err := sql.Open("postgres", ownerDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	worker, err := sql.Open("postgres", workerDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer worker.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	s := schedulerStore{db: worker}
	id := func() string {
		t.Helper()
		var value string
		if err := owner.QueryRowContext(ctx, "SELECT gen_random_uuid()::text").Scan(&value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := owner.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	tenant := id()
	exec("INSERT INTO browseai.tenants(id,name) VALUES($1,'scheduler Go fixture')", tenant)
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		for _, q := range []string{
			"DELETE FROM browseai.scheduler_slots WHERE tenant_id=$1",
			"DELETE FROM browseai.leases WHERE tenant_id=$1",
		} {
			if _, err := owner.ExecContext(cleanup, q, tenant); err != nil {
				t.Error("test-only cleanup failed", err)
			}
		}
	}()
	entries := make([]schedulerEntry, 4)
	for i := range entries {
		project, task := id(), id()
		repo := int64(9855000 + i)
		name := fmt.Sprintf("fixture/go-scheduler-%d", repo)
		exec("SELECT browseai.provision_github_binding($1,9855009,$2,$3,1,2)", tenant, repo, name)
		exec("INSERT INTO browseai.projects(id,tenant_id,name,repository_id,repository,code_branch) VALUES($1,$2,'fixture',$3,$4,'main')", project, tenant, repo, name)
		exec("INSERT INTO browseai.tasks(id,tenant_id,project_id,name,stage_count) VALUES($1,$2,$3,'fixture',1)", task, tenant, project)
		entries[i] = schedulerEntry{
			TenantID: tenant, Task: taskRecord{ID: task, ProjectID: project, State: taskQueued, Count: 1, Max: 5},
			Branch: verifiedBranch{repositoryID: repo, branch: "main"}, Eligible: true, EnqueuedAt: time.Unix(int64(i+1), 0),
		}
	}
	candidates, err := planSchedulerCandidates(entries, 3)
	if err != nil || len(candidates) != 3 {
		t.Fatal("fixture planning failed", err)
	}
	first := candidates[0]
	if _, err := (schedulerStore{db: owner}).reserve(ctx, first); !errors.Is(err, errForbidden) {
		t.Fatal("owner role accepted", err)
	}
	// Extra privileges fail closed before any operation.
	exec("GRANT SELECT ON browseai.scheduler_slots TO browseai_scheduler")
	_, excess := s.reserve(ctx, first)
	exec("REVOKE SELECT ON browseai.scheduler_slots FROM browseai_scheduler")
	if !errors.Is(excess, errForbidden) {
		t.Fatal("overprivileged role accepted", excess)
	}
	type result struct {
		fence int64
		err   error
	}
	out := make(chan result, 4)
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			fence, err := s.reserve(ctx, first)
			out <- result{fence, err}
		}()
	}
	wg.Wait()
	close(out)
	var fence int64
	for r := range out {
		if r.err != nil {
			t.Fatal(r.err)
		}
		if r.fence > 0 {
			if fence != 0 {
				t.Fatal("duplicate reserve won")
			}
			fence = r.fence
		}
	}
	if fence == 0 {
		t.Fatal("missing durable winner")
	}
	// A new service object observes the durable record after a simulated
	// process restart; no retry or lease renewal is performed.
	reopened := schedulerStore{db: worker}
	if got, err := reopened.inspectReservation(ctx, first); err != nil || got.Outcome != "held" || got.Fence != fence {
		t.Fatal("durable reservation not found", got, err)
	}
	missing := first
	missing.ProjectID = id()
	if got, err := reopened.inspectReservation(ctx, missing); err != nil || got.Outcome != "unknown" {
		t.Fatal("foreign project disclosed reservation", got, err)
	}
	exec("UPDATE browseai.leases SET expires_at=clock_timestamp()-interval '1 second' WHERE fence=$1", fence)
	if got, err := reopened.inspectReservation(ctx, first); err != nil || got.Outcome != "expired" || got.Fence != fence {
		t.Fatal("expired reservation not retained", got, err)
	}
	// The snapshot includes all blocking rows, even expired fences.
	snapshot, err := reopened.snapshot(ctx)
	if err != nil {
		t.Fatal("snapshot failed", err)
	}
	seen := 0
	for _, e := range snapshot {
		if e.TenantID != tenant {
			continue
		}
		seen++
		if e.Eligible || (e.Task.ID == first.TaskID && !e.LeaseHeld) {
			t.Fatal("incomplete stage plan or missing lease in snapshot")
		}
	}
	if seen != 4 {
		t.Fatal("incomplete fixture snapshot", seen)
	}
	exec("INSERT INTO browseai.stages(tenant_id,task_id,stage_id,ordinal,weight,instruction,acceptance) VALUES($1,$2,'stage',0,1,'fixture',ARRAY['gate'])", tenant, first.TaskID)
	snapshot, err = reopened.snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range snapshot {
		if e.Task.ID == first.TaskID {
			found = e.Eligible && e.LeaseHeld
		}
	}
	if !found {
		t.Fatal("audited binding and complete stage plan not observed")
	}
	entries[0].LeaseHeld = true
	more, err := s.reservePlanned(ctx, entries, 3)
	if err != nil || len(more) != 2 {
		t.Fatal("capacity planning failed", err, len(more))
	}
	if ok, err := s.releaseWait(ctx, tenant, first.TaskID, 1, fence, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"); err != nil || ok {
		t.Fatal("queued reservation released as wait", err)
	}
	if ok, err := s.reacquireRepair(ctx, tenant, first.TaskID, 2, fence, first.TaskID); err != nil || ok {
		t.Fatal("unobserved repair admitted", err)
	}
	if ok, err := s.reacquireNext(ctx, tenant, first.TaskID, 3, fence, first.TaskID); err != nil || ok {
		t.Fatal("unaccepted next stage admitted", err)
	}
	if ok, err := s.cancelUnstarted(ctx, tenant, first.TaskID, 0, fence); err != nil || !ok {
		t.Fatal("pristine cancellation failed", err)
	}
	if old, err := s.reserve(ctx, first); err != nil || old != 0 {
		t.Fatal("stale reservation reopened", err)
	}
	if got, err := reopened.inspectReservation(ctx, first); err != nil || got.Outcome != "cancelled" || got.Fence != fence {
		t.Fatal("cancellation history unavailable", got, err)
	}
	first.Revision++
	if fresh, err := s.reserve(ctx, first); err != nil || fresh <= fence {
		t.Fatal("new revision did not receive fresh fence", err)
	}
	cancelled, stop := context.WithCancel(ctx)
	stop()
	if _, err := s.reserve(cancelled, first); !errors.Is(err, errSchedulerUncertain) {
		t.Fatal("cancelled operation not stopped", err)
	}
	t.Log("SCHEDULER_GO_ROLE_CAPACITY_REPLAY_PASS")
}
