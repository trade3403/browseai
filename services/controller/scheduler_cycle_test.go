package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"
)

func TestSchedulerLoopStopsOnUncertainty(t *testing.T) {
	calls := 0
	err := runSchedulerCycles(context.Background(), time.Second, func(context.Context) (schedulerCycleResult, error) {
		calls++
		return schedulerCycleResult{}, errSchedulerUncertain
	})
	if !errors.Is(err, errSchedulerUncertain) || calls != 1 {
		t.Fatal("uncertain cycle was retried", calls, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err = runSchedulerCycles(ctx, time.Second, func(context.Context) (schedulerCycleResult, error) {
		t.Fatal("cancelled runner executed")
		return schedulerCycleResult{}, nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestPostgresSchedulerCycleIntegration(t *testing.T) {
	if os.Getenv("BROWSEAI_TEST_OWNER_DSN") == "" {
		t.Skip("requires PostgreSQL fixture")
	}
	ownerDSN := os.Getenv("BROWSEAI_TEST_CYCLE_OWNER_DSN")
	workerDSN := os.Getenv("BROWSEAI_TEST_CYCLE_SCHEDULER_DSN")
	if ownerDSN == "" || workerDSN == "" {
		t.Fatal("missing isolated scheduler cycle fixture")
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
	var database string
	if err := owner.QueryRowContext(ctx, "SELECT current_database()").Scan(&database); err != nil || database != "browseai_scheduler_gate_test" {
		t.Fatal("not isolated fixture", database, err)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := owner.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	// Only in the disposable clone. No operational cleanup procedure.
	exec("DELETE FROM browseai.scheduler_slots")
	exec("DELETE FROM browseai.leases")
	exec("UPDATE browseai.tasks SET state='STOPPED',suspended_state=NULL WHERE state NOT IN ('STOPPED','COMPLETED')")
	const tenant = "00000000-0000-4000-8000-000000008950"
	exec("INSERT INTO browseai.tenants(id,name) VALUES($1,'cycle fixture')", tenant)
	var waiting schedulerCandidate
	for i := 0; i < 5; i++ {
		project := fmt.Sprintf("00000000-0000-4000-8000-%012d", 8951+i)
		task := fmt.Sprintf("00000000-0000-4000-8000-%012d", 8961+i)
		repo := int64(89500 + i)
		name := fmt.Sprintf("fixture/cycle-%d", i)
		exec("SELECT browseai.provision_github_binding($1,89599,$2,$3,1,2)", tenant, repo, name)
		exec("INSERT INTO browseai.projects(id,tenant_id,name,repository_id,repository,code_branch) VALUES($1,$2,'cycle',$3,$4,'main')", project, tenant, repo, name)
		exec("INSERT INTO browseai.tasks(id,tenant_id,project_id,name,stage_count) VALUES($1,$2,$3,'cycle',1)", task, tenant, project)
		exec("INSERT INTO browseai.stages(tenant_id,task_id,stage_id,ordinal,weight,instruction,acceptance) VALUES($1,$2,'stage',0,1,'fixture',ARRAY['gate'])", tenant, task)
		if i == 0 {
			waiting = schedulerCandidate{TenantID: tenant, ProjectID: project, TaskID: task, Branch: verifiedBranch{repositoryID: repo, branch: "main"}}
		}
	}
	s := schedulerStore{db: worker}
	fence, err := s.reserve(ctx, waiting)
	if err != nil || fence <= 0 {
		t.Fatal("fixture reservation failed", fence, err)
	}
	for i, state := range []string{"READY", "AWAIT_APPROVAL", "DEVELOPING"} {
		exec("UPDATE browseai.tasks SET state=$2,revision=$3 WHERE id=$1", waiting.TaskID, state, i+1)
	}
	const sha = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	exec("UPDATE browseai.tasks SET state='WAIT_CI',revision=4,code_sha=$2 WHERE id=$1", waiting.TaskID, sha)
	exec("WITH a AS (INSERT INTO browseai.audit_logs(tenant_id,actor_id,action,resource_id,revision) VALUES($1,$1,'task.observe_commit',$2,4) RETURNING id,tenant_id,resource_id,revision,action) INSERT INTO browseai.events(tenant_id,audit_id,kind,resource_id,revision) SELECT tenant_id,id,action,resource_id,revision FROM a", tenant, waiting.TaskID)
	if ok, err := s.releaseWait(ctx, tenant, waiting.TaskID, 4, fence, sha); err != nil || !ok {
		t.Fatal("fixture wait release failed", err)
	}
	exec("UPDATE browseai.leases SET expires_at=clock_timestamp()+interval '20 seconds' WHERE fence=$1", fence)
	got, err := s.cycle(ctx)
	if err != nil || got.Renewed != 1 || len(got.Reserved) != 3 {
		t.Fatal("cycle failed", got, err)
	}
	got, err = s.cycle(ctx)
	if err != nil || got.Renewed != 0 || len(got.Reserved) != 0 {
		t.Fatal("cycle repeated mutations", got, err)
	}
	var slots, leases, queued int
	if err := owner.QueryRowContext(ctx, "SELECT (SELECT count(*) FROM browseai.scheduler_slots),(SELECT count(*) FROM browseai.leases),(SELECT count(*) FROM browseai.tasks WHERE tenant_id=$1 AND state='QUEUED')", tenant).Scan(&slots, &leases, &queued); err != nil || slots != 3 || leases != 4 || queued != 4 {
		t.Fatal("unexpected capacity or task advancement", slots, leases, queued, err)
	}
	// The disabled main fixture must reject the loop without mutating it.
	disabled, err := sql.Open("postgres", os.Getenv("BROWSEAI_TEST_SCHEDULER_DSN"))
	if err != nil {
		t.Fatal(err)
	}
	defer disabled.Close()
	if _, err := (schedulerStore{db: disabled}).cycle(ctx); err == nil {
		t.Fatal("disabled gate admitted cycle")
	}
	t.Log("SCHEDULER_ATOMIC_CYCLE_GATE_ON_PASS")
}
