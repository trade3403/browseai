package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// Capture only a bounded amount of stderr from the synthetic CI fixture.
// Never enable this for real user profiles or persist its contents.
type browserDesktopFixtureLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *browserDesktopFixtureLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if remaining := 16384 - l.buf.Len(); remaining > 0 {
		if remaining > len(p) {
			remaining = len(p)
		}
		_, _ = l.buf.Write(p[:remaining])
	}
	return len(p), nil
}

func (l *browserDesktopFixtureLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

func TestBrowserDesktopFixtureLogBound(t *testing.T) {
	var l browserDesktopFixtureLog
	p := bytes.Repeat([]byte("x"), 20000)
	if n, err := l.Write(p); err != nil || n != len(p) || len(l.String()) != 16384 {
		t.Fatal("fixture diagnostic log is not bounded")
	}
	if n, err := l.Write([]byte("tail")); err != nil || n != 4 || len(l.String()) != 16384 {
		t.Fatal("fixture diagnostic log grew after limit")
	}
}

func TestBrowserDesktopPlanRejectsMissingRuntime(t *testing.T) {
	if program, args, home, err := browserDesktopPlan("/var/lib", nil, nil); err == nil || program != "" || args != nil || home != "" {
		t.Fatal("missing runtime accepted")
	}
}

// Run only in a dedicated private mount/network namespace on Linux CI.
// No real account, external page, CDP port or public VNC service is used.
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
	otherGrant := browserProfileGrant{Tenant: "00000000-0000-4000-8000-000000008790", Profile: "00000000-0000-4000-8000-000000008791"}
	otherID := browserRuntimeIdentity{UID: 46005, GID: 46005}
	identities, err := newBrowserRuntimeMap([]browserRuntimeBinding{
		{Grant: grant, Identity: id},
		{Grant: otherGrant, Identity: otherID},
	})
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
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Second)
	defer cancel()
	token, err := newBrowserCredential()
	if err != nil {
		t.Fatal(err)
	}
	in := browserProfileRequest{ID: grant.Tenant, Reservation: grant.Profile, Generation: 1, Fence: 1}
	var revoked atomic.Bool
	check := func(_ context.Context, got browserProfileRequest, credential string) (browserProfileGrant, error) {
		if revoked.Load() || got != in || credential != token {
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
	var diagnostics browserDesktopFixtureLog
	outcomes, err := scope.startManagedDesktopPreview(ctx, in, token, check, identities, runtimeRoot, &diagnostics)
	if err != nil {
		t.Fatal("managed desktop launch rejected", err)
	}
	joined := false
	defer func() {
		cancel()
		if !joined {
			if outcome := <-outcomes; outcome.Err != nil {
				t.Error("managed desktop cleanup failed", outcome.Err)
			}
		}
	}()
	if _, err := scope.beginSupervision(ctx); err == nil {
		t.Fatal("duplicate supervisor accepted")
	}
	if err := scope.startDesktopPreview(ctx, in, token, check, identities, runtimeRoot, nil); err == nil {
		t.Fatal("duplicate desktop launch accepted")
	}
	// Probe each readiness signal independently. The X11 probe must also
	// run without root privileges: its server is owned by the fixture UID.
	credential, err := browserRuntimeCredential(id)
	if err != nil {
		t.Fatal(err)
	}
	desktopDisplay := waitBrowserFixtureDesktop(t, ctx, scope, credential, root, leaf, &diagnostics)
	var registry browserRuntimeRegistry
	sessions := &browserViewFixtureSessions{users: make(map[sessionDigest]principal)}
	register := func(scope *browserRuntimeScope, in browserProfileRequest, grant browserProfileGrant, token string, check browserProfileChecker) (*browserRuntimeEntry, *browserViewConnection) {
		t.Helper()
		target := browserViewTarget{Claim: in, Grant: grant}
		entry, err := scope.registerLiveRuntime(&registry, sessions, func(ctx context.Context, _ principal, got browserViewTarget, control bool) error {
			if got != target || control {
				return errBrowserNode
			}
			current, err := check(ctx, in, token)
			if err != nil || current != grant {
				return errBrowserNode
			}
			return nil
		})
		if err != nil {
			t.Fatal("live scope registration failed", err)
		}
		userToken, err := (sessionService{store: sessions}).issueVerified(ctx, principal{tenantID: grant.Tenant, userID: grant.Profile, role: roleUser})
		if err != nil {
			t.Fatal(err)
		}
		gate, err := registry.lookup(target)
		if err != nil || gate != entry.gate {
			t.Fatal("registered gate unavailable")
		}
		view, err := gate.open(ctx, userToken)
		if err != nil {
			t.Fatal("registered viewer denied", err)
		}
		return entry, view
	}
	entry, view := register(scope, in, grant, token, check)
	// Launch a second real Chromium/Xvfb instance under a different
	// tenant, UID, profile, Xauthority and cgroup while the first is live.
	otherTenant := filepath.Join(runtimeRoot, otherGrant.Tenant)
	otherLeaf := filepath.Join(otherTenant, otherGrant.Profile)
	if err := os.Mkdir(otherTenant, 0711); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(otherLeaf, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(otherLeaf, int(otherID.UID), int(otherID.GID)); err != nil {
		t.Fatal(err)
	}
	otherToken, err := newBrowserCredential()
	if err != nil {
		t.Fatal(err)
	}
	otherIn := browserProfileRequest{ID: otherGrant.Tenant, Reservation: otherGrant.Profile, Generation: 1, Fence: 1}
	var otherRevoked atomic.Bool
	otherCheck := func(_ context.Context, got browserProfileRequest, secret string) (browserProfileGrant, error) {
		if otherRevoked.Load() || got != otherIn || secret != otherToken {
			return browserProfileGrant{}, errBrowserNode
		}
		return otherGrant, nil
	}
	otherRuntime, err := acquireAuthorizedBrowserRuntime(ctx, control, runtimeRoot, otherIn, otherToken, otherCheck, identities)
	if err != nil {
		t.Fatal(err)
	}
	otherScope, err := newBrowserRuntimeScope(parent, otherRuntime)
	if err != nil {
		otherRuntime.close()
		t.Fatal(err)
	}
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), 15*time.Second)
		defer stop()
		if err := otherScope.stop(cleanup); err != nil {
			t.Error("second desktop cleanup failed", err)
		}
	}()
	otherCtx, cancelOther := context.WithCancel(ctx)
	defer cancelOther()
	var otherDiagnostics browserDesktopFixtureLog
	otherOutcomes, err := otherScope.startManagedDesktopPreview(otherCtx, otherIn, otherToken, otherCheck, identities, runtimeRoot, &otherDiagnostics)
	if err != nil {
		t.Fatal("second desktop launch rejected", err)
	}
	otherJoined := false
	defer func() {
		cancelOther()
		if !otherJoined {
			if outcome := <-otherOutcomes; outcome.Err != nil {
				t.Error("second desktop supervisor cleanup failed", outcome.Err)
			}
		}
	}()
	otherCredential, err := browserRuntimeCredential(otherID)
	if err != nil {
		t.Fatal(err)
	}
	otherDisplay := waitBrowserFixtureDesktop(t, ctx, otherScope, otherCredential, root, otherLeaf, &otherDiagnostics)
	otherEntry, otherView := register(otherScope, otherIn, otherGrant, otherToken, otherCheck)
	if desktopDisplay == otherDisplay || scope.name == otherScope.name {
		t.Fatal("desktop instances share display or cgroup")
	}
	assertBrowserFixtureIsolation(t, ctx, scope, credential, leaf, otherDisplay, otherLeaf)
	assertBrowserFixtureIsolation(t, ctx, otherScope, otherCredential, otherLeaf, desktopDisplay, leaf)
	t.Log("BROWSER_REAL_DUAL_TENANT_DESKTOP_ISOLATION_PASS")
	if duplicate, err := acquireBrowserProfile(control, grant.Tenant, grant.Profile); err == nil {
		duplicate.close()
		t.Fatal("desktop released profile prematurely")
	}
	verifyBrowserRealVNC(t, ctx, scope, credential, in, grant, token, check, desktopDisplay, leaf, false)
	verifyBrowserRealVNC(t, ctx, scope, credential, in, grant, token, check, desktopDisplay, leaf, true)
	// Revoke the actual launch claim while a real desktop is running.
	revoked.Store(true)
	select {
	case outcome := <-outcomes:
		joined = true
		if outcome.Reason != browserRuntimeClaimLost || outcome.Err != nil {
			t.Fatalf("desktop revocation teardown failed: %+v", outcome)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("desktop supervisor did not finish after revocation")
	}
	select {
	case <-view.closed:
	default:
		t.Fatal("runtime revocation did not close registered viewer")
	}
	if _, err := registry.lookup(entry.target); err == nil {
		t.Fatal("revoked runtime still discoverable")
	}
	if scope.finishRegisteredRuntime() == nil {
		t.Fatal("runtime registry released before viewer drain")
	}
	if entry.gate.finishDrained(view) != nil || scope.finishRegisteredRuntime() != nil {
		t.Fatal("confirmed runtime retirement failed")
	}
	if gate, err := registry.lookup(otherEntry.target); err != nil || gate.validate(ctx, otherView, false) != nil {
		t.Fatal("first runtime retirement revoked second tenant")
	}
	t.Log("BROWSER_REAL_RUNTIME_REGISTRY_FENCING_PASS")
	t.Log("BROWSER_REAL_DESKTOP_REVOCATION_PASS")
	if err := scope.stop(ctx); err != nil {
		t.Fatal("confirmed stop is not idempotent", err)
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
	// The second real desktop must still display its own live pixels
	// and retain its profile lock after the first has been retired.
	select {
	case <-otherScope.done:
		t.Fatal("first desktop revocation stopped the second desktop")
	default:
	}
	verifyBrowserRealVNC(t, otherCtx, otherScope, otherCredential, otherIn, otherGrant, otherToken, otherCheck, otherDisplay, otherLeaf, false)
	if duplicate, err := acquireBrowserProfile(control, otherGrant.Tenant, otherGrant.Profile); err == nil {
		duplicate.close()
		t.Fatal("second desktop released its profile lock prematurely")
	}
	t.Log("BROWSER_REAL_DUAL_TENANT_SURVIVOR_PASS")
	otherRevoked.Store(true)
	select {
	case outcome := <-otherOutcomes:
		otherJoined = true
		if outcome.Reason != browserRuntimeClaimLost || outcome.Err != nil {
			t.Fatalf("second desktop teardown failed: %+v", outcome)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("second desktop supervisor did not finish")
	}
	select {
	case <-otherView.closed:
	default:
		t.Fatal("second runtime viewer not revoked")
	}
	if otherEntry.gate.finishDrained(otherView) != nil || otherScope.finishRegisteredRuntime() != nil {
		t.Fatal("second runtime retirement failed")
	}
	t.Log("BROWSER_REAL_RUNTIME_REGISTRY_DRAIN_PASS")
	if _, err := os.Stat(filepath.Join(root, otherScope.name)); !os.IsNotExist(err) {
		t.Fatal("second desktop scope survived teardown", err)
	}
	otherAgain, err := acquireBrowserProfile(control, otherGrant.Tenant, otherGrant.Profile)
	if err != nil {
		t.Fatal("second desktop lock not released", err)
	}
	defer otherAgain.close()
	t.Log("BROWSER_REAL_DUAL_TENANT_CLEANUP_PASS")
}

func waitBrowserFixtureDesktop(t *testing.T, ctx context.Context, scope *browserRuntimeScope, credential *syscall.Credential, root, leaf string, diagnostics *browserDesktopFixtureLog) string {
	t.Helper()
	deadline := time.Now().Add(25 * time.Second)
	var lastWindow string
	for {
		select {
		case <-scope.done:
			t.Fatalf("desktop leader exited before readiness; stderr=%q", diagnostics.String())
		default:
		}
		display, renderer, processes := inspectBrowserDesktopFixture(t, filepath.Join(root, scope.name), leaf, credential.Uid)
		window := false
		if display != "" {
			probeCtx, stop := context.WithTimeout(ctx, time.Second)
			cmd := exec.CommandContext(probeCtx, "/usr/bin/setpriv", "--no-new-privs", "--inh-caps=-all", "--ambient-caps=-all", "--", "/usr/bin/xwininfo", "-root", "-tree")
			cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C", "DISPLAY=" + display, "XAUTHORITY=" + filepath.Join(leaf, "Xauthority")}
			cmd.SysProcAttr = &syscall.SysProcAttr{Credential: credential}
			raw, err := cmd.CombinedOutput()
			stop()
			window = err == nil && strings.Contains(string(raw), browserDesktopTitle)
			if len(raw) > 2048 {
				raw = raw[:2048]
			}
			lastWindow = string(raw)
		}
		if window && renderer {
			t.Log("BROWSER_REAL_DESKTOP_WINDOW_PASS")
			t.Log("BROWSER_RENDERER_NAMESPACE_PASS")
			return display
		}
		if time.Now().After(deadline) {
			t.Fatalf("desktop readiness failed: display=%q window=%t sandbox_renderer=%t processes=%s x11=%q stderr=%q", display, window, renderer, processes, lastWindow, diagnostics.String())
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// Probe access with the same unprivileged identity and contained cgroup
// used by that browser. Use its own cookie against the foreign display;
// also verify that the foreign Xauthority cannot be read from disk.
func assertBrowserFixtureIsolation(t *testing.T, ctx context.Context, scope *browserRuntimeScope, credential *syscall.Credential, leaf, foreignDisplay, foreignLeaf string) {
	t.Helper()
	probe, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(probe, "/usr/bin/setpriv", "--no-new-privs", "--inh-caps=-all", "--ambient-caps=-all", "--", "/usr/bin/xwininfo", "-root", "-tree")
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C", "DISPLAY=" + foreignDisplay, "XAUTHORITY=" + filepath.Join(leaf, "Xauthority")}
	scope.mu.Lock()
	if scope.dir == nil || scope.stopConfirmed || !scope.supervised {
		scope.mu.Unlock()
		t.Fatal("desktop scope unavailable for isolation probe")
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Credential: credential, UseCgroupFD: true, CgroupFD: int(scope.dir.Fd())}
	var output browserDesktopFixtureLog
	cmd.Stdout, cmd.Stderr = &output, &output
	err := cmd.Start()
	scope.mu.Unlock()
	if err != nil {
		t.Fatal("foreign display probe failed to start", err)
	}
	if err := cmd.Wait(); err == nil || probe.Err() != nil || !strings.Contains(output.String(), "unable to open display") {
		t.Fatalf("foreign display was accessible or denial unconfirmed: %v", err)
	}
	// Only ask whether the foreign cookie can be read; never print it.
	probeFile, stop := context.WithTimeout(ctx, 3*time.Second)
	defer stop()
	fileCmd := exec.CommandContext(probeFile, "/usr/bin/setpriv", "--no-new-privs", "--inh-caps=-all", "--ambient-caps=-all", "--", "/usr/bin/test", "-r", filepath.Join(foreignLeaf, "Xauthority"))
	fileCmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C"}
	scope.mu.Lock()
	if scope.dir == nil || scope.stopConfirmed {
		scope.mu.Unlock()
		t.Fatal("desktop scope unavailable for file isolation probe")
	}
	fileCmd.SysProcAttr = &syscall.SysProcAttr{Credential: credential, UseCgroupFD: true, CgroupFD: int(scope.dir.Fd())}
	err = fileCmd.Start()
	scope.mu.Unlock()
	if err != nil {
		t.Fatal("foreign profile probe failed to start", err)
	}
	err = fileCmd.Wait()
	exit, ok := err.(*exec.ExitError)
	if !ok || exit.ExitCode() != 1 || probeFile.Err() != nil {
		t.Fatal("foreign Xauthority access was not denied")
	}
}

// Chrome can rewrite argv[0] to a space-separated process title. Check the
// exact role token in either representation, and authenticate the executable
// separately using the kernel's /proc/PID/exe identity.
func browserFixtureRendererRole(cmdline []byte) bool {
	for _, arg := range strings.Fields(strings.ReplaceAll(string(cmdline), "\x00", " ")) {
		if arg == "--type=renderer" {
			return true
		}
	}
	return false
}

func TestBrowserFixtureRendererRole(t *testing.T) {
	for _, fixture := range []struct {
		cmdline string
		want    bool
	}{
		{"/opt/google/chrome/chrome\x00--type=renderer\x00", true},
		{"/opt/google/chrome/chrome --type=renderer --user-data-dir=/var/lib/fixture/chrome-profile\x00", true},
		{"/opt/google/chrome/chrome\x00--type=renderer-helper\x00", false},
		{"/opt/google/chrome/chrome --type=gpu-process\x00", false},
		{"", false},
	} {
		if browserFixtureRendererRole([]byte(fixture.cmdline)) != fixture.want {
			t.Fatal("incorrect renderer role classification")
		}
	}
}

func inspectBrowserDesktopFixture(t *testing.T, scopePath, leaf string, uid uint32) (string, bool, string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(scopePath, "cgroup.procs"))
	if err != nil {
		t.Fatal(err)
	}
	chrome, err := os.Stat(browserDesktopChrome)
	if err != nil {
		t.Fatal("cannot identify trusted Chrome executable", err)
	}
	rendererUID := "Uid:"
	for i := 0; i < 4; i++ {
		rendererUID += "\t" + strconv.FormatUint(uint64(uid), 10)
	}
	display, renderer := "", false
	var processes []string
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
		// Do not log rewritten argv[0], which can contain the whole command.
		exe, exeErr := os.Readlink(filepath.Join(proc, "exe"))
		if len(processes) < 32 && exeErr == nil {
			processes = append(processes, filepath.Base(exe))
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
		if !browserFixtureRendererRole(cmdline) {
			continue
		}
		actual, err := os.Stat(filepath.Join(proc, "exe"))
		if err != nil || !os.SameFile(chrome, actual) {
			if len(processes) < 32 {
				processes = append(processes, "renderer executable identity unavailable")
			}
			continue
		}
		status, err := os.ReadFile(filepath.Join(proc, "status"))
		if err != nil {
			continue
		}
		nested := false
		var security []string
		for _, line := range strings.Split(string(status), "\n") {
			if strings.HasPrefix(line, "NSpid:") || strings.HasPrefix(line, "Uid:") || strings.HasPrefix(line, "Seccomp:") || strings.HasPrefix(line, "NoNewPrivs:") || strings.HasPrefix(line, "CapEff:") {
				security = append(security, line)
			}
			if strings.HasPrefix(line, "NSpid:") && len(strings.Fields(line)) >= 3 {
				nested = true
			}
		}
		if len(processes) < 32 {
			processes = append(processes, "renderer:"+strings.Join(security, " "))
		}
		if nested && strings.Contains(string(status), "Seccomp:\t2") &&
			strings.Contains(string(status), "NoNewPrivs:\t1") &&
			strings.Contains(string(status), rendererUID) &&
			strings.Contains(string(status), "CapEff:\t0000000000000000") {
			renderer = true
		}
	}
	return display, renderer, strings.Join(processes, "; ")
}
