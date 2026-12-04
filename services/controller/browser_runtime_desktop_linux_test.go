package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestBrowserDesktopPlanRejectsMissingRuntime(t *testing.T) {
	if program, args, home, err := browserDesktopPlan("/var/lib", nil, nil); err == nil || program != "" || args != nil || home != "" {
		t.Fatal("missing runtime accepted")
	}
}

// Run only in a dedicated private mount/network namespace on Linux CI.
// No real account, external page, CDP port or VNC service is used.
func TestBrowserRuntimeRealDesktop(t *testing.T) {
	if os.Getenv("BROWSEAI_REQUIRE_DESKTOP_TEST") != "1" {
		t.Skip("requires dedicated isolated desktop fixture")
	}
	if os.Geteuid() != 0 || !browserDesktopEnvironmentReady() {
		t.Fatal("isolated privileged desktop fixture required")
	}
	for _, path := range []string{browserDesktopChrome, "/usr/bin/Xvfb", "/usr/bin/xauth", "/usr/bin/xvfb-run", "/usr/bin/xwininfo"} {
		if !trustedBrowserProgram(path) {
			t.Fatal("trusted desktop dependency unavailable:", path)
		}
	}
	root, err := os.MkdirTemp("/sys/fs/cgroup", "browseai-desktop-")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := os.Remove(root); err != nil {
			t.Error("desktop cgroup cleanup:", err)
		}
	}()
	parent, err := os.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer parent.Close()

	grant := browserProfileGrant{Tenant: "00000000-0000-4000-8000-000000008786", Profile: "00000000-0000-4000-8000-000000008787"}
	id := browserRuntimeIdentity{UID: 46004, GID: 46004}
	identities, err := newBrowserRuntimeMap([]browserRuntimeBinding{{Grant: grant, Identity: id}})
	if err != nil {
		t.Fatal(err)
	}
	control := t.TempDir()
	if err := os.Chmod(control, 0700); err != nil {
		t.Fatal(err)
	}
	runtimeRoot, err := os.MkdirTemp("/var/lib", "browseai-desktop-test-")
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
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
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
		t.Fatal(err)
	}
	defer func() {
		if runtime.hold != nil {
			cleanup, stop := context.WithTimeout(context.Background(), 12*time.Second)
			defer stop()
			if err := scope.stop(cleanup); err != nil {
				t.Error("desktop teardown failed", err)
			}
		}
	}()
	if err := scope.startDesktopPreview(ctx, in, token, check, identities, runtimeRoot); err != nil {
		t.Fatal("desktop launch rejected", err)
	}
	if err := scope.startDesktopPreview(ctx, in, token, check, identities, runtimeRoot); err == nil {
		t.Fatal("duplicate desktop launch accepted")
	}
	// Wait for both the actual X11 window and a namespace-sandboxed renderer.
	deadline := time.Now().Add(25 * time.Second)
	for {
		select {
		case <-scope.done:
			t.Fatal("desktop leader exited before readiness")
		default:
		}
		display, renderer := inspectBrowserDesktopFixture(t, filepath.Join(root, scope.name), leaf)
		if display != "" && renderer {
			probeCtx, stop := context.WithTimeout(ctx, time.Second)
			cmd := exec.CommandContext(probeCtx, "/usr/bin/xwininfo", "-root", "-tree")
			cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C", "DISPLAY=" + display, "XAUTHORITY=" + filepath.Join(leaf, "Xauthority")}
			raw, err := cmd.Output()
			stop()
			if err == nil && strings.Contains(string(raw), browserDesktopTitle) {
				t.Log("BROWSER_REAL_DESKTOP_WINDOW_PASS")
				t.Log("BROWSER_RENDERER_NAMESPACE_PASS")
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("X11 window or namespace renderer was not ready")
		}
		time.Sleep(100 * time.Millisecond)
	}
	if duplicate, err := acquireBrowserProfile(control, grant.Tenant, grant.Profile); err == nil {
		duplicate.close()
		t.Fatal("desktop released profile prematurely")
	}
	if err := scope.stop(ctx); err != nil {
		t.Fatal("desktop stop not confirmed", err)
	}
	if _, err := os.Stat(filepath.Join(root, scope.name)); !os.IsNotExist(err) {
		t.Fatal("desktop scope survived teardown", err)
	}
	again, err := acquireBrowserProfile(control, grant.Tenant, grant.Profile)
	if err != nil {
		t.Fatal("desktop lock not released", err)
	}
	defer again.close()
	t.Log("BROWSER_REAL_DESKTOP_LIFECYCLE_PASS")
}

func inspectBrowserDesktopFixture(t *testing.T, scopePath, leaf string) (string, bool) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(scopePath, "cgroup.procs"))
	if err != nil {
		t.Fatal(err)
	}
	display, renderer := "", false
	for _, pid := range strings.Fields(string(raw)) {
		if n, err := strconv.Atoi(pid); err != nil || n < 2 {
			t.Fatal("unexpected process identifier")
		}
		proc := filepath.Join("/proc", pid)
		cmdline, err := os.ReadFile(filepath.Join(proc, "cmdline"))
		if err != nil {
			continue // transient browser helper may already have exited
		}
		args := strings.Split(strings.TrimRight(string(cmdline), "\x00"), "\x00")
		if len(args) == 0 {
			continue
		}
		if filepath.Base(args[0]) == "Xvfb" {
			var noTCP, auth bool
			for i := 1; i < len(args); i++ {
				if strings.HasPrefix(args[i], ":") {
					if n, err := strconv.Atoi(strings.TrimPrefix(args[i], ":")); err == nil && n >= 0 && n <= 65535 {
						display = args[i]
					}
				}
				if i+1 < len(args) {
					noTCP = noTCP || args[i] == "-nolisten" && args[i+1] == "tcp"
					auth = auth || args[i] == "-auth" && args[i+1] == filepath.Join(leaf, "Xauthority")
				}
			}
			if !noTCP || !auth {
				t.Fatal("Xvfb is missing TCP denial or Xauthority")
			}
		}
		if filepath.Base(args[0]) != "chrome" || !strings.Contains(string(cmdline), "--type=renderer\x00") {
			continue
		}
		status, err := os.ReadFile(filepath.Join(proc, "status"))
		if err != nil {
			continue
		}
		nested := false
		for _, line := range strings.Split(string(status), "\n") {
			if strings.HasPrefix(line, "NSpid:") && len(strings.Fields(line)) >= 3 {
				nested = true
			}
		}
		if nested && strings.Contains(string(status), "Seccomp:\t2") &&
			strings.Contains(string(status), "NoNewPrivs:\t1") &&
			strings.Contains(string(status), "Uid:\t46004\t46004\t46004\t46004") &&
			strings.Contains(string(status), "CapEff:\t0000000000000000") {
			renderer = true
		}
	}
	return display, renderer
}
