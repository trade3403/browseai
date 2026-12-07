package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBrowserTrustedProgramRejectsUntrusted(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "program")
	if err := os.WriteFile(file, []byte("fixture"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"", "/", "relative", "/usr/bin/../bin/sleep", file} {
		if trustedBrowserProgram(name) {
			t.Fatalf("untrusted executable accepted: %q", name)
		}
	}
}

func TestBrowserRuntimeRealCgroupLifecycle(t *testing.T) {
	if os.Getenv("BROWSEAI_REQUIRE_UID_TEST") != "1" {
		t.Skip("requires dedicated privileged Linux CI fixture")
	}
	if os.Geteuid() != 0 {
		t.Fatal("privileged fixture required")
	}
	root, err := os.MkdirTemp("/sys/fs/cgroup", "browseai-test-")
	if err != nil {
		t.Fatal("cgroup v2 fixture unavailable", err)
	}
	defer func() {
		if err := os.Remove(root); err != nil {
			t.Error("fixture cgroup not removed", err)
		}
	}()
	parent, err := os.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer parent.Close()

	grant := browserProfileGrant{Tenant: "00000000-0000-4000-8000-000000008784", Profile: "00000000-0000-4000-8000-000000008785"}
	id := browserRuntimeIdentity{UID: 46003, GID: 46003}
	identities, err := newBrowserRuntimeMap([]browserRuntimeBinding{{Grant: grant, Identity: id}})
	if err != nil {
		t.Fatal(err)
	}
	control := t.TempDir()
	if err := os.Chmod(control, 0700); err != nil {
		t.Fatal(err)
	}
	runtimeRoot, err := os.MkdirTemp("/var/lib", "browseai-runtime-test-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(runtimeRoot)
	if err := os.Chmod(runtimeRoot, 0711); err != nil {
		t.Fatal(err)
	}
	tenant := filepath.Join(runtimeRoot, grant.Tenant)
	leaf := filepath.Join(tenant, grant.Profile)
	if err := os.Mkdir(tenant, 0711); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(leaf, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(leaf, int(id.UID), int(id.GID)); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	token, err := newBrowserCredential()
	if err != nil {
		t.Fatal(err)
	}
	in := browserProfileRequest{ID: grant.Tenant, Reservation: grant.Profile, Generation: 1, Fence: 1}
	check := func(_ context.Context, got browserProfileRequest, credential string) (browserProfileGrant, error) {
		if got != in || credential != token {
			return browserProfileGrant{}, errBrowserNode
		}
		return grant, nil
	}
	runtime, err := acquireAuthorizedBrowserRuntime(ctx, control, runtimeRoot, in, token, check, identities)
	if err != nil {
		t.Fatal(err)
	}
	scope, err := newBrowserRuntimeScope(parent, runtime)
	if err != nil {
		runtime.close()
		t.Fatal("scope allocation failed", err)
	}
	defer func() {
		if runtime.hold != nil {
			cleanup, stop := context.WithTimeout(context.Background(), 10*time.Second)
			defer stop()
			if err := scope.stop(cleanup); err != nil {
				t.Error("fixture teardown failed", err)
			}
		}
	}()
	if err := scope.startTrustedChild(ctx, in, token, check, identities, "/usr/bin/dash", []string{"-c", "/usr/bin/sleep 60 & wait"}); err != nil {
		t.Fatal("atomic child creation failed", err)
	}
	if err := scope.startTrustedChild(ctx, in, token, check, identities, "/usr/bin/sleep", []string{"60"}); err == nil {
		t.Fatal("duplicate launch accepted")
	}
	deadline := time.Now().Add(4 * time.Second)
	for {
		raw, err := os.ReadFile(filepath.Join(root, scope.name, "cgroup.procs"))
		if err != nil {
			t.Fatal(err)
		}
		pids := strings.Fields(string(raw))
		if len(pids) >= 2 {
			for _, pid := range pids {
				status, err := os.ReadFile(filepath.Join("/proc", pid, "status"))
				if err != nil {
					t.Fatal(err)
				}
				for _, expected := range []string{"Uid:\t46003\t46003\t46003\t46003", "Gid:\t46003\t46003\t46003\t46003", "NoNewPrivs:\t1", "CapEff:\t0000000000000000"} {
					if !strings.Contains(string(status), expected) {
						t.Fatalf("unexpected child security state: %s", expected)
					}
				}
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("process tree was not contained")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if duplicate, err := acquireBrowserProfile(control, grant.Tenant, grant.Profile); err == nil {
		duplicate.close()
		t.Fatal("runtime lock released while children were running")
	}
	if err := scope.stop(ctx); err != nil {
		t.Fatal("confirmed teardown failed", err)
	}
	if _, err := os.Stat(filepath.Join(root, scope.name)); !os.IsNotExist(err) {
		t.Fatal("scope still exists", err)
	}
	again, err := acquireBrowserProfile(control, grant.Tenant, grant.Profile)
	if err != nil {
		t.Fatal("profile lock not released after confirmed stop", err)
	}
	if err := again.close(); err != nil {
		t.Fatal(err)
	}
	t.Log("BROWSER_REAL_CGROUP_LIFECYCLE_PASS")

	// The leader exits while its child is still alive. The supervisor must
	// kill the surviving child, remove the scope and only then unlock.
	runtime, err = acquireAuthorizedBrowserRuntime(ctx, control, runtimeRoot, in, token, check, identities)
	if err != nil {
		t.Fatal(err)
	}
	scope, err = newBrowserRuntimeScope(parent, runtime)
	if err != nil {
		runtime.close()
		t.Fatal(err)
	}
	if err := scope.startTrustedChild(ctx, in, token, check, identities, "/usr/bin/dash", []string{"-c", "/usr/bin/sleep 60 & exit 0"}); err != nil {
		t.Fatal("leader exit fixture launch failed", err)
	}
	select {
	case <-scope.done:
	case <-time.After(3 * time.Second):
		t.Fatal("fixture leader did not exit")
	}
	if populated, err := readBrowserCgroupPopulated(scope.dir); err != nil || !populated {
		t.Fatal("fixture did not leave a surviving child", err)
	}
	if duplicate, err := acquireBrowserProfile(control, grant.Tenant, grant.Profile); err == nil {
		duplicate.close()
		t.Fatal("leader exit released profile while child survived")
	}
	outcomes, err := scope.beginSupervision(ctx)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case outcome := <-outcomes:
		if outcome.Reason != browserRuntimeLeaderExit || outcome.Err != nil {
			t.Fatalf("leader exit cleanup failed: %+v", outcome)
		}
	case <-time.After(15 * time.Second):
		// Join the supervisor before fixture cleanup touches scope state.
		cancel()
		<-outcomes
		t.Fatal("leader exit cleanup timed out")
	}
	if _, err := os.Stat(filepath.Join(root, scope.name)); !os.IsNotExist(err) {
		t.Fatal("orphan scope survived teardown", err)
	}
	again, err = acquireBrowserProfile(control, grant.Tenant, grant.Profile)
	if err != nil {
		t.Fatal("orphan cleanup did not release profile lock", err)
	}
	defer again.close()
	t.Log("BROWSER_REAL_RUNTIME_LEADER_EXIT_PASS")
}
