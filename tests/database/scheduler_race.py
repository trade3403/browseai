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
# Test-only owner cleanup; no operational release function in this batch.
query("DELETE FROM browseai.scheduler_slots")
query(f"DELETE FROM browseai.leases WHERE tenant_id IN ('{tenant(0)}','{tenant(1)}')")
print("SCHEDULER_ATOMIC_CAPACITY_BRANCH_REPLAY_PASS")
