"""Real PostgreSQL concurrent scheduler reservation tests; synthetic IDs only."""
import concurrent.futures
import subprocess
import threading

def query(sql):
    return subprocess.check_output(
        ["psql", "-X", "-qAt", "-v", "ON_ERROR_STOP=1", "-c", sql],
        text=True, timeout=30).strip()

def uid(n):
    return f"00000000-0000-4000-8000-{n:012d}"

def tenant(n):
    return uid(9600 + n % 2)

def project(n):
    return uid(9700 + n)

def task(n):
    return uid(9800 + n)

def repo(n):
    return 9900 if n in (0, 1) else 9900 + n

def reserve(n, revision=0, branch="feat/scheduler", isolation="READ COMMITTED"):
    return query(f"""BEGIN ISOLATION LEVEL {isolation};
SET LOCAL SESSION AUTHORIZATION browseai_scheduler;
SET LOCAL lock_timeout='15s';
SELECT coalesce(browseai.reserve_scheduler_slot('{tenant(n)}','{task(n)}',{revision},{repo(n)},'{branch}')::text,'denied');
COMMIT;""")

query(f"""INSERT INTO browseai.tenants(id,name) VALUES
('{tenant(0)}','Scheduler fixture A'),('{tenant(1)}','Scheduler fixture B');""")
for n in range(6):
    query(f"""SELECT browseai.provision_github_binding('{tenant(n)}',{9960+n%2},{repo(n)},'fixture/scheduler-{repo(n)}',9910,9911);
INSERT INTO browseai.projects(id,tenant_id,name,repository_id,repository,code_branch)
VALUES('{project(n)}','{tenant(n)}','Scheduler fixture',{repo(n)},'fixture/scheduler-{repo(n)}','feat/scheduler');
INSERT INTO browseai.tasks(id,tenant_id,project_id,name,stage_count)
VALUES('{task(n)}','{tenant(n)}','{project(n)}','Scheduler fixture',1);""")
assert reserve(0, revision=1) == "denied"
assert reserve(0, branch="wrong") == "denied"
assert reserve(0, isolation="REPEATABLE READ") == "denied"
assert query("SELECT count(*) FROM browseai.scheduler_slots") == "0"
barrier = threading.Barrier(6)

def contender(n):
    barrier.wait(timeout=10)
    return n, reserve(n)

with concurrent.futures.ThreadPoolExecutor(max_workers=6) as pool:
    results = list(pool.map(contender, range(6)))
winners = [(n, int(fence)) for n, fence in results if fence.isdigit()]
assert len(winners) == 3, results
assert len({repo(n) for n, _ in winners}) == 3, results
assert query("SELECT count(*) FROM browseai.scheduler_slots") == "3"
for n, fence in winners:
    assert reserve(n) == "denied"
    assert query(f"SELECT fence FROM browseai.scheduler_slots WHERE task_id='{task(n)}'") == str(fence)
    assert query(f"SELECT state FROM browseai.tasks WHERE id='{task(n)}'") == "QUEUED"
# Role cannot read slot rows or directly mutate task state.
for sql in ["SELECT * FROM browseai.scheduler_slots", "UPDATE browseai.tasks SET state='READY'"]:
    result = subprocess.run(["psql", "-X", "-qAt", "-v", "ON_ERROR_STOP=1", "-c",
                             f"SET SESSION AUTHORIZATION browseai_scheduler; {sql}"],
                            capture_output=True, text=True, timeout=15)
    assert result.returncode != 0 and "permission denied" in result.stderr, result.stderr
# Application has no permission to execute the scheduler function.
result = subprocess.run(["psql", "-X", "-qAt", "-v", "ON_ERROR_STOP=1", "-c",
                         f"SET SESSION AUTHORIZATION browseai_app; SELECT browseai.reserve_scheduler_slot('{tenant(0)}','{task(0)}',0,{repo(0)},'feat/scheduler')"],
                        capture_output=True, text=True, timeout=15)
assert result.returncode != 0 and "permission denied" in result.stderr, result.stderr
# Release requires the current audited WAIT_CI observation, not merely
# a stale revision, elapsed lease or a request to stop.
n, fence = winners[0]
sha = "a" * 40

def release(revision=4, digest=sha, owner=tenant(n), lease_fence=fence):
    return query(f"""BEGIN;
SET LOCAL SESSION AUTHORIZATION browseai_scheduler;
SET LOCAL lock_timeout='15s';
SELECT browseai.release_scheduler_wait_slot('{owner}','{task(n)}',{revision},{lease_fence},'{digest}');
COMMIT;""")

assert release() == "f"
query(f"UPDATE browseai.leases SET expires_at=clock_timestamp()-interval '1 second' WHERE fence={fence}")
assert release() == "f"
query(f"UPDATE browseai.tasks SET state='WAIT_CI',revision=4,code_sha='{sha}' WHERE id='{task(n)}'")
assert release() == "f", "unaudited WAIT_CI accepted"
query(f"""WITH a AS (
INSERT INTO browseai.audit_logs(tenant_id,actor_id,action,resource_id,revision)
VALUES('{tenant(n)}','{uid(9999)}','task.observe_commit','{task(n)}',4)
RETURNING id,tenant_id,resource_id,revision,action)
INSERT INTO browseai.events(tenant_id,audit_id,kind,resource_id,revision)
SELECT tenant_id,id,action,resource_id,revision FROM a;""")
assert release(revision=3) == "f"
assert release(digest="b" * 40) == "f"
assert release(owner=tenant(n+1)) == "f"
assert release(lease_fence=fence+100000) == "f"
assert query("SELECT count(*) FROM browseai.scheduler_slots") == "3"

# Two workers observe the same transition. Exactly one releases capacity.
with concurrent.futures.ThreadPoolExecutor(max_workers=2) as pool:
    released = list(pool.map(lambda _: release(), range(2)))
assert sorted(released) == ["f", "t"], released
assert query("SELECT count(*) FROM browseai.scheduler_slots") == "2"
assert query(f"SELECT count(*) FROM browseai.leases WHERE fence={fence}") == "1"
assert query(f"SELECT count(*) FROM browseai.scheduler_wait_releases WHERE fence={fence} AND task_revision=4 AND code_sha='{sha}'") == "1"
assert query(f"SELECT state FROM browseai.tasks WHERE id='{task(n)}'") == "WAIT_CI"
# A new project may use the free execution slot, but the original branch
# remains occupied, even though its lease deadline has elapsed.
winning_repos = {repo(i) for i, _ in winners}
free = next(i for i in range(6) if repo(i) not in winning_repos)
assert reserve(free).isdigit()
assert query("SELECT count(*) FROM browseai.scheduler_slots") == "3"
assert release() == "f"
assert query("SELECT count(*) FROM browseai.scheduler_slots") == "3"
assert query(f"SELECT count(*) FROM browseai.leases WHERE fence={fence}") == "1"
if n in (0, 1):
    assert reserve(1-n) == "denied"
# Deny public application access, including the receipt.
for sql in [
    "SELECT * FROM browseai.scheduler_wait_releases",
    f"SELECT browseai.release_scheduler_wait_slot('{tenant(n)}','{task(n)}',4,{fence},'{sha}')",
]:
    result = subprocess.run(["psql", "-X", "-qAt", "-v", "ON_ERROR_STOP=1", "-c",
                             f"SET SESSION AUTHORIZATION browseai_app; {sql}"],
                            capture_output=True, text=True, timeout=15)
    assert result.returncode != 0 and "permission denied" in result.stderr, result.stderr
print("SCHEDULER_WAIT_SLOT_RELEASE_FENCE_REPLAY_PASS")
# Record a CI failure through the existing trusted owner primitive.
failure = query(f"""SELECT browseai.record_github_ci_failure(
'{tenant(n)}','{task(n)}',4,'{project(n)}',{9960+n%2},{repo(n)},'feat/scheduler','{sha}',
1,'{'b' * 64}','push',99001,1,ARRAY[99002]::bigint[],clock_timestamp());""")
assert len(failure) == 36, failure

def reacquire(revision=5, lease_fence=fence, failure_id=failure, owner=tenant(n)):
    return query(f"""BEGIN;
SET LOCAL SESSION AUTHORIZATION browseai_scheduler;
SET LOCAL lock_timeout='15s';
SELECT browseai.reacquire_scheduler_repair_slot('{owner}','{task(n)}',{revision},{lease_fence},'{failure_id}');
COMMIT;""")

def cancel(i, lease_fence, revision=0, owner=None):
    return query(f"""BEGIN;
SET LOCAL SESSION AUTHORIZATION browseai_scheduler;
SET LOCAL lock_timeout='15s';
SELECT browseai.cancel_unstarted_scheduler_slot('{owner or tenant(i)}','{task(i)}',{revision},{lease_fence});
COMMIT;""")

assert reacquire() == "f", "expired fence accepted"
# Fixture-only extension simulates a still-live reconciled branch lease;
# the scheduler functions themselves must never extend it.
query(f"UPDATE browseai.leases SET expires_at=clock_timestamp()+interval '5 minutes' WHERE fence={fence}")
assert reacquire() == "f", "full capacity bypassed"
assert cancel(n, fence, revision=5) == "f"
c, cf = winners[1]
assert cancel(c, cf, revision=1) == "f"
assert cancel(c, cf, owner=tenant(c+1)) == "f"
with concurrent.futures.ThreadPoolExecutor(max_workers=2) as pool:
    cancelled = list(pool.map(lambda _: cancel(c, cf), range(2)))
assert sorted(cancelled) == ["f", "t"], cancelled
assert query(f"SELECT revision FROM browseai.tasks WHERE id='{task(c)}'") == "1"
assert query(f"SELECT count(*) FROM browseai.leases WHERE fence={cf}") == "0"
assert query(f"SELECT count(*) FROM browseai.scheduler_unstarted_cancellations WHERE fence={cf}") == "1"
assert reserve(c) == "denied", "stale reserve reopened cancelled slot"
assert reacquire(revision=4) == "f"
assert reacquire(lease_fence=fence+100000) == "f"
assert reacquire(failure_id=uid(9998)) == "f"
assert reacquire(owner=tenant(n+1)) == "f"
before = query(f"SELECT expires_at::text FROM browseai.leases WHERE fence={fence}")
with concurrent.futures.ThreadPoolExecutor(max_workers=2) as pool:
    repaired = list(pool.map(lambda _: reacquire(), range(2)))
assert sorted(repaired) == ["f", "t"], repaired
assert query("SELECT count(*) FROM browseai.scheduler_slots") == "3"
assert query(f"SELECT fence FROM browseai.scheduler_slots WHERE task_id='{task(n)}'") == str(fence)
assert query(f"SELECT expires_at::text FROM browseai.leases WHERE fence={fence}") == before
assert query(f"SELECT state FROM browseai.tasks WHERE id='{task(n)}'") == "CI_FAILED"
assert query(f"SELECT count(*) FROM browseai.github_ci_failures WHERE id='{failure}' AND repair_at IS NULL") == "1"
assert cancel(n, fence, revision=5) == "f"
# A fresh revision may reserve the cancelled task after another pristine
# reservation is cancelled; it receives a new fencing token.
free_fence = int(query(f"SELECT fence FROM browseai.scheduler_slots WHERE task_id='{task(free)}'"))
assert cancel(free, free_fence) == "t"
fresh = reserve(c, revision=1)
assert fresh.isdigit() and int(fresh) > cf
assert cancel(c, cf, revision=1) == "f"
assert query("SELECT count(*) FROM browseai.scheduler_slots") == "3"
print("SCHEDULER_CANCEL_REPAIR_REACQUIRE_PASS")
# A different live reservation proceeds through the real owner-only
# acceptance/decision SQL using synthetic evidence, not real attestation.
j, jf = winners[2]
next_sha = "c" * 40
actor, verifier, key = uid(9951), uid(9952), uid(9953)
push_id, pr_id, approval, decision = (uid(i) for i in range(9954, 9958))
query(f"""INSERT INTO browseai.users(id,login,password_hash) VALUES('{actor}','scheduler-fixture-admin','fixture-only');
INSERT INTO browseai.memberships(tenant_id,user_id,role) VALUES('{tenant(j)}','{actor}','platform_admin');
UPDATE browseai.tasks SET stage_count=2,state='WAIT_CI',revision=4,code_sha='{next_sha}' WHERE id='{task(j)}';
INSERT INTO browseai.stages(tenant_id,task_id,stage_id,ordinal,weight,instruction,acceptance)
VALUES('{tenant(j)}','{task(j)}','first',0,1,'fixture first',ARRAY['gate']),
('{tenant(j)}','{task(j)}','second',1,1,'fixture second',ARRAY['gate']);
WITH a AS (
INSERT INTO browseai.audit_logs(tenant_id,actor_id,action,resource_id,revision)
VALUES('{tenant(j)}','{actor}','task.observe_commit','{task(j)}',4)
RETURNING id,tenant_id,actor_id,action,resource_id,revision)
INSERT INTO browseai.events(tenant_id,audit_id,kind,resource_id,revision)
SELECT tenant_id,id,action,resource_id,revision FROM a;
SELECT browseai.register_github_verifier('{tenant(j)}',{9960+j%2},{repo(j)},'{verifier}','{key}',
decode(repeat('e5',32),'hex'),clock_timestamp()-interval '1 minute',clock_timestamp()+interval '1 day','{uid(9958)}');""")
assert query(f"""BEGIN;
SET LOCAL SESSION AUTHORIZATION browseai_scheduler;
SELECT browseai.release_scheduler_wait_slot('{tenant(j)}','{task(j)}',4,{jf},'{next_sha}');
COMMIT;""") == "t"
query(f"""DO $$
DECLARE e browseai.github_ci_evidence%ROWTYPE; n timestamptz:=clock_timestamp();
BEGIN
e.id:='{push_id}'; e.tenant_id:='{tenant(j)}'; e.project_id:='{project(j)}'; e.task_id:='{task(j)}';
e.task_revision:=4; e.installation_id:={9960+j%2}; e.repository_id:={repo(j)};
e.code_branch:='feat/scheduler'; e.head_sha:='{next_sha}'; e.event_type:='push';
e.workflow_id:=99010; e.workflow_name:='fixture'; e.workflow_path:='.github/workflows/ci.yml';
e.source_digest:=repeat('d',64); e.run_id:=99011; e.attempt:=1;
e.job_ids:=ARRAY[99012]::bigint[]; e.required_jobs:=ARRAY['gate'];
e.verifier_id:='{verifier}'; e.key_id:='{key}'; e.statement:=convert_to('synthetic scheduler fixture','UTF8');
e.signature:=decode(repeat('e6',64),'hex'); e.evidence_digest:=sha256(e.statement||e.signature);
e.observed_at:=n; e.issued_at:=n; e.expires_at:=n+interval '25 seconds'; e.created_at:=n;
INSERT INTO browseai.github_ci_evidence SELECT (e).*;
e.id:='{pr_id}'; e.event_type:='pull_request'; e.base_branch:='main';
e.base_sha:=repeat('e',40); e.merge_sha:=repeat('f',40); e.pr_number:=99013;
e.run_id:=99014; e.signature:=decode(repeat('e7',64),'hex'); e.evidence_digest:=sha256(e.statement||e.signature);
INSERT INTO browseai.github_ci_evidence SELECT (e).*;
IF NOT browseai.accept_github_ci('{tenant(j)}','{task(j)}',4,'{actor}','{approval}',
'{push_id}',(SELECT evidence_digest FROM browseai.github_ci_evidence WHERE id='{push_id}'),
'{pr_id}',e.evidence_digest,99010,repeat('d',64)) THEN RAISE EXCEPTION 'fixture acceptance failed'; END IF;
IF NOT browseai.decide_github_stage('{tenant(j)}','{task(j)}',5,'{approval}','{actor}','{decision}','next_stage')
THEN RAISE EXCEPTION 'fixture stage decision failed'; END IF;
END $$;""")

def next_slot(revision=6, lease_fence=jf, decision_id=decision, owner=tenant(j)):
    return query(f"""BEGIN;
SET LOCAL SESSION AUTHORIZATION browseai_scheduler;
SET LOCAL lock_timeout='15s';
SELECT browseai.reacquire_scheduler_next_slot('{owner}','{task(j)}',{revision},{lease_fence},'{decision_id}');
COMMIT;""")

assert query(f"SELECT state||':'||stage_index FROM browseai.tasks WHERE id='{task(j)}'") == "QUEUED:1"
query(f"UPDATE browseai.leases SET expires_at=clock_timestamp()-interval '1 second' WHERE fence={jf}")
assert next_slot() == "f"
query(f"UPDATE browseai.leases SET expires_at=clock_timestamp()+interval '5 minutes' WHERE fence={jf}")
assert next_slot(revision=5) == "f"
assert next_slot(lease_fence=jf+100000) == "f"
assert next_slot(decision_id=uid(9997)) == "f"
assert next_slot(owner=tenant(j+1)) == "f"
query(f"UPDATE browseai.github_repositories SET enabled=false WHERE tenant_id='{tenant(j)}' AND repository_id={repo(j)}")
assert next_slot() == "f"
query(f"UPDATE browseai.github_repositories SET enabled=true WHERE tenant_id='{tenant(j)}' AND repository_id={repo(j)}")
# Fill the vacant capacity with a different project.
used = {repo(i) for i in (n, c, j)}
spare = next(i for i in range(6) if repo(i) not in used)
spare_revision = int(query(f"SELECT revision FROM browseai.tasks WHERE id='{task(spare)}'"))
spare_fence = reserve(spare, revision=spare_revision)
assert spare_fence.isdigit()
assert next_slot() == "f"
assert cancel(spare, int(spare_fence), revision=spare_revision) == "t"
deadline = query(f"SELECT expires_at::text FROM browseai.leases WHERE fence={jf}")
with concurrent.futures.ThreadPoolExecutor(max_workers=2) as pool:
    advanced = list(pool.map(lambda _: next_slot(), range(2)))
assert sorted(advanced) == ["f", "t"], advanced
assert query("SELECT count(*) FROM browseai.scheduler_slots") == "3"
assert query(f"SELECT fence FROM browseai.scheduler_slots WHERE task_id='{task(j)}'") == str(jf)
assert query(f"SELECT expires_at::text FROM browseai.leases WHERE fence={jf}") == deadline
assert query(f"SELECT state||':'||revision FROM browseai.tasks WHERE id='{task(j)}'") == "QUEUED:6"
assert cancel(j, jf, revision=6) == "f"
print("SCHEDULER_ACCEPTED_NEXT_STAGE_REACQUIRE_PASS")
# Test-only cleanup, not an operational recovery procedure.
query("DELETE FROM browseai.scheduler_unstarted_cancellations")
query("DELETE FROM browseai.scheduler_wait_releases")
query("DELETE FROM browseai.scheduler_slots")
query(f"DELETE FROM browseai.leases WHERE tenant_id IN ('{tenant(0)}','{tenant(1)}')")
print("SCHEDULER_ATOMIC_CAPACITY_BRANCH_REPLAY_PASS")
