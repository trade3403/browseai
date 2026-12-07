"""Gate-on multi-connection lifecycle tests on a disposable CI database clone."""
import concurrent.futures
import os
import subprocess
import threading

assert os.environ.get("GITHUB_ACTIONS") == "true"
assert os.environ.get("PGDATABASE") == "browseai_scheduler_gate_test"
assert os.environ.get("PGHOST") == "127.0.0.1"

def query(sql):
    return subprocess.check_output(
        ["psql", "-X", "-qAt", "-v", "ON_ERROR_STOP=1", "-c", sql],
        text=True, timeout=30).strip()

def worker(sql):
    return query("BEGIN; SET LOCAL SESSION AUTHORIZATION browseai_scheduler; "
                 "SET LOCAL lock_timeout='10s'; " + sql + "; COMMIT;")

def race(call, count=8):
    barrier = threading.Barrier(count)
    def run(_):
        barrier.wait(timeout=10)
        return call()
    with concurrent.futures.ThreadPoolExecutor(max_workers=count) as pool:
        return list(pool.map(run, range(count)))

tenant = "00000000-0000-4000-8000-000000008901"
project = "00000000-0000-4000-8000-000000008902"
task = "00000000-0000-4000-8000-000000008903"
other = "00000000-0000-4000-8000-000000008904"
approval = "00000000-0000-4000-8000-000000008905"
sha = "a" * 40
# This destructive preparation is ONLY on the disposable CI clone.
query("""DELETE FROM browseai.scheduler_slots;
DELETE FROM browseai.leases;
UPDATE browseai.tasks SET state='STOPPED',suspended_state=NULL
WHERE state NOT IN ('QUEUED','STOPPED','COMPLETED');""")
assert query("SELECT browseai.enable_scheduler_gate()") == "t"
query(f"""INSERT INTO browseai.tenants(id,name) VALUES('{tenant}','gate race fixture');
SELECT browseai.provision_github_binding('{tenant}',89101,89102,'fixture/gate-race',1,2);
INSERT INTO browseai.projects(id,tenant_id,name,repository_id,repository,code_branch)
VALUES('{project}','{tenant}','gate race',89102,'fixture/gate-race','main');
INSERT INTO browseai.tasks(id,tenant_id,project_id,name,stage_count)
VALUES('{task}','{tenant}','{project}','first',1),('{other}','{tenant}','{project}','second',1);
INSERT INTO browseai.stages(tenant_id,task_id,stage_id,ordinal,weight,instruction,acceptance)
VALUES('{tenant}','{task}','stage',0,1,'fixture',ARRAY['gate']),
('{tenant}','{other}','stage',0,1,'fixture',ARRAY['gate']);""")

def reserve(target):
    return worker(f"SELECT coalesce(browseai.reserve_scheduler_slot('{tenant}','{target}',0,89102,'main')::text,'denied')")

fence = reserve(task)
assert fence.isdigit()
assert reserve(other) == "denied"
# Synthetic persisted transitions use the enabled gate. No browser send.
query(f"""UPDATE browseai.tasks SET state='READY',revision=1 WHERE id='{task}';
UPDATE browseai.tasks SET state='AWAIT_APPROVAL',revision=2 WHERE id='{task}';
UPDATE browseai.tasks SET state='DEVELOPING',revision=3 WHERE id='{task}';
UPDATE browseai.tasks SET state='WAIT_CI',revision=4,code_sha='{sha}' WHERE id='{task}';
WITH a AS (
INSERT INTO browseai.audit_logs(tenant_id,actor_id,action,resource_id,revision)
VALUES('{tenant}','{approval}','task.observe_commit','{task}',4)
RETURNING id,tenant_id,resource_id,revision,action)
INSERT INTO browseai.events(tenant_id,audit_id,kind,resource_id,revision)
SELECT tenant_id,id,action,resource_id,revision FROM a;""")
assert worker(f"SELECT browseai.release_scheduler_wait_slot('{tenant}','{task}',4,{fence},'{sha}')") == "t"
assert query("SELECT count(*) FROM browseai.scheduler_slots") == "0"
assert reserve(other) == "denied", "WAIT_CI lost branch ownership"
query(f"UPDATE browseai.leases SET expires_at=clock_timestamp()+interval '20 seconds' WHERE fence={fence}")
deadline = query(f"SELECT expires_at::text FROM browseai.leases WHERE fence={fence}")

def renew(revision=4, expected=deadline):
    return worker(f"""SELECT coalesce(browseai.renew_scheduler_lease(
'{tenant}','{task}',{revision},{fence},'{expected}')::text,'denied')""")

assert renew(3) == "denied"
query(f"UPDATE browseai.github_repositories SET enabled=false WHERE tenant_id='{tenant}'")
assert renew() == "denied"
query(f"UPDATE browseai.github_repositories SET enabled=true WHERE tenant_id='{tenant}'")
results = race(renew)
winners = [r for r in results if r != "denied"]
assert len(winners) == 1, results
assert query(f"SELECT expires_at::text FROM browseai.leases WHERE fence={fence}") == winners[0]
assert query("SELECT count(*) FROM browseai.scheduler_slots") == "0"
assert renew() == "denied"
assert reserve(other) == "denied"
print("SCHEDULER_WAIT_CI_CONCURRENT_RENEWAL_PASS")

def reconcile(revision=5):
    return query(f"""SELECT browseai.reconcile_scheduler_terminal(
'{tenant}','{task}',{revision},{fence},'{approval}',sha256('synthetic offline check'::bytea))""")

assert reconcile(4) == "f", "nonterminal release"
query(f"UPDATE browseai.tasks SET state='STOPPED',revision=5 WHERE id='{task}'")
assert reconcile() == "f", "live lease released"
assert renew(5, winners[0]) == "denied"
# Legacy delete must be denied even without a slot FK to protect the lease.
result = subprocess.run(["psql", "-X", "-qAt", "-v", "ON_ERROR_STOP=1", "-c",
    f"SET SESSION AUTHORIZATION browseai_app; SET browseai.tenant_id='{tenant}'; "
    f"DELETE FROM browseai.leases WHERE fence={fence}"], capture_output=True, text=True, timeout=15)
assert result.returncode != 0 and "scheduler reconciliation required" in result.stderr, result.stderr
query(f"UPDATE browseai.leases SET expires_at=clock_timestamp()-interval '1 second' WHERE fence={fence}")
assert reserve(other) == "denied"
assert renew(5, winners[0]) == "denied"
results = race(reconcile, 4)
assert results.count("t") == 1 and results.count("f") == 3, results
assert query(f"SELECT count(*) FROM browseai.scheduler_terminal_releases WHERE fence={fence} AND task_revision=5") == "1"
assert query(f"SELECT count(*) FROM browseai.leases WHERE fence={fence}") == "0"
fresh = reserve(other)
assert fresh.isdigit() and int(fresh) > int(fence)
assert reconcile() == "f"
assert query(f"SELECT count(*) FROM browseai.leases WHERE fence={fresh}") == "1"
print("SCHEDULER_SLOTLESS_TERMINAL_CONCURRENT_RELEASE_PASS")
