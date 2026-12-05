package main

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The fixture creates a single connected socket pair inside the private
// network namespace. The listener is closed before x11vnc starts; no VNC
// address, port, password or command is accepted from a request.
func browserFixtureVNCPair(ctx context.Context) (net.Conn, *os.File, error) {
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		return nil, nil, err
	}
	defer listener.Close()
	if err := listener.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		return nil, nil, err
	}
	dialer := net.Dialer{Timeout: 2 * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp4", listener.Addr().String())
	if err != nil {
		return nil, nil, err
	}
	peer, err := listener.AcceptTCP()
	if err != nil {
		conn.Close()
		return nil, nil, err
	}
	defer peer.Close()
	if peer.RemoteAddr().String() != conn.LocalAddr().String() ||
		peer.LocalAddr().String() != conn.RemoteAddr().String() {
		conn.Close()
		return nil, nil, errBrowserNode
	}
	fd, err := peer.File()
	if err != nil {
		conn.Close()
		return nil, nil, err
	}
	return conn, fd, nil
}

func browserFixtureVNCHandshake(client io.ReadWriter) error {
	if browserRFBFixtureExchange(client, nil, []byte(browserRFBVersion)) != nil ||
		browserRFBFixtureExchange(client, []byte(browserRFBVersion), []byte{1, 1}) != nil ||
		browserRFBFixtureExchange(client, []byte{1}, []byte{0, 0, 0, 0}) != nil ||
		browserRFBWrite(client, []byte{1}) != nil {
		return errBrowserNode
	}
	var init [24]byte
	if _, err := io.ReadFull(client, init[:]); err != nil ||
		binary.BigEndian.Uint16(init[:2]) != 1536 || binary.BigEndian.Uint16(init[2:4]) != 864 {
		return errBrowserNode
	}
	size := binary.BigEndian.Uint32(init[20:])
	if size > 4096 {
		return errBrowserNode
	}
	if _, err := io.CopyN(io.Discard, client, int64(size)); err != nil {
		return errBrowserNode
	}
	// Request 32-bit little-endian true color (B,G,R,pad) and raw rectangles.
	pixel := []byte{0, 0, 0, 0, 32, 24, 0, 1, 0, 255, 0, 255, 0, 255, 16, 8, 0, 0, 0, 0}
	if browserRFBWrite(client, pixel) != nil ||
		browserRFBWrite(client, []byte{2, 0, 0, 1, 0, 0, 0, 0}) != nil {
		return errBrowserNode
	}
	return nil
}

// Request the complete fixed-size synthetic desktop like a real RFB
// viewer, but compare only the original 64x64 page region. Verify raw
// rectangle bounds, non-overlap and complete coverage before accepting
// the sample. No framebuffer bytes leave the isolated test.
func browserFixtureVNCFrame(client io.ReadWriter, color [3]byte) (bool, error) {
	const width, height = 1536, 864
	const origin, side = 500, 64
	request := []byte{3, 0, 0, 0, 0, 0, 6, 0, 3, 96}
	if browserRFBWrite(client, request) != nil {
		return false, errBrowserNode
	}
	var header [4]byte
	if _, err := io.ReadFull(client, header[:]); err != nil || header[0] != 0 {
		return false, errBrowserNode
	}
	rectangles := int(binary.BigEndian.Uint16(header[2:]))
	if rectangles == 0 || rectangles > 4096 {
		return false, errBrowserNode
	}
	seen := make([]bool, width*height)
	total, matching := 0, 0
	for i := 0; i < rectangles; i++ {
		var rect [12]byte
		if _, err := io.ReadFull(client, rect[:]); err != nil || binary.BigEndian.Uint32(rect[8:]) != 0 {
			return false, errBrowserNode
		}
		x, y := int(binary.BigEndian.Uint16(rect[:2])), int(binary.BigEndian.Uint16(rect[2:4]))
		w, h := int(binary.BigEndian.Uint16(rect[4:6])), int(binary.BigEndian.Uint16(rect[6:8]))
		if w == 0 || h == 0 || x+w > width || y+h > height {
			return false, errBrowserNode
		}
		pixels := make([]byte, w*h*4)
		if _, err := io.ReadFull(client, pixels); err != nil {
			return false, errBrowserNode
		}
		for row := 0; row < h; row++ {
			for col := 0; col < w; col++ {
				px, py := x+col, y+row
				index := py*width + px
				if seen[index] {
					return false, errBrowserNode
				}
				seen[index] = true
				total++
				if px >= origin && px < origin+side && py >= origin && py < origin+side {
					offset := (row*w + col) * 4
					if pixels[offset] == color[0] && pixels[offset+1] == color[1] && pixels[offset+2] == color[2] {
						matching++
					}
				}
			}
		}
	}
	return total == width*height && matching*100 >= 90*side*side, nil
}

// Check the actual framebuffer after each distinct trusted input transition.
func browserFixtureExpectColor(t *testing.T, client io.ReadWriter, color [3]byte) {
	t.Helper()
	for attempt := 0; attempt < 10; attempt++ {
		matched, err := browserFixtureVNCFrame(client, color)
		if err != nil {
			t.Fatal("real VNC framebuffer decode failed", err)
		}
		if matched {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatalf("VNC framebuffer did not reach expected BGR color %x", color)
}

// Xvfb has no window manager. Establish the actual X11 input focus in
// the isolated fixture, rather than relying on a DOM focus indication.
// This helper only queries and focuses the known synthetic window. All
// key and pointer events must still traverse the authorized RFB relay.
func browserFixtureXCommand(t *testing.T, ctx context.Context, scope *browserRuntimeScope, credential *syscall.Credential, display, leaf, program string, args ...string) string {
	t.Helper()
	if !trustedBrowserProgram(program) || !trustedBrowserProgram("/usr/bin/setpriv") {
		t.Fatal("trusted X11 helper unavailable")
	}
	probe, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(probe, "/usr/bin/setpriv", append([]string{"--no-new-privs", "--inh-caps=-all", "--ambient-caps=-all", "--", program}, args...)...)
	cmd.Dir = "/"
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C.UTF-8", "HOME=" + leaf, "DISPLAY=" + display, "XAUTHORITY=" + filepath.Join(leaf, "Xauthority")}
	var output browserDesktopFixtureLog
	cmd.Stdout, cmd.Stderr = &output, &output
	cmd.WaitDelay = time.Second
	scope.mu.Lock()
	if scope.dir == nil || scope.stopConfirmed || !scope.supervised || probe.Err() != nil {
		scope.mu.Unlock()
		t.Fatal("X11 probe scope unavailable")
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Credential: credential, UseCgroupFD: true, CgroupFD: int(scope.dir.Fd())}
	err := cmd.Start()
	scope.mu.Unlock()
	if err != nil {
		t.Fatal("contained X11 helper failed to start", err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("X11 helper failed: %v: %q", err, output.String())
	}
	return strings.TrimSpace(output.String())
}

func browserFixtureFocus(t *testing.T, ctx context.Context, scope *browserRuntimeScope, credential *syscall.Credential, display, leaf string) {
	t.Helper()
	run := func(args ...string) string {
		return browserFixtureXCommand(t, ctx, scope, credential, display, leaf, "/usr/bin/xdotool", args...)
	}
	window := run("search", "--onlyvisible", "--name", "^BrowseAI desktop fixture")
	if id, err := strconv.ParseUint(window, 10, 32); err != nil || id == 0 {
		t.Fatalf("expected one synthetic Chrome window, got %q", window)
	}
	run("windowfocus", "--sync", window)
	if focused := run("getwindowfocus"); focused != window {
		t.Fatalf("X11 focus mismatch: got %q want %q", focused, window)
	}
	t.Log("BROWSER_REAL_CONTROL_X11_FOCUS_PASS")
}

// Read the X server pointer mask without injecting or releasing any input.
// Check actual position and button state independently of Chromium's DOM.
func browserFixturePointerState(t *testing.T, ctx context.Context, scope *browserRuntimeScope, credential *syscall.Credential, display, leaf string, down bool) {
	t.Helper()
	const probe = `import ctypes as c
x = c.CDLL("libX11.so.6")
x.XOpenDisplay.argtypes = [c.c_char_p]
x.XOpenDisplay.restype = c.c_void_p
x.XDefaultRootWindow.argtypes = [c.c_void_p]
x.XDefaultRootWindow.restype = c.c_ulong
x.XQueryPointer.argtypes = [c.c_void_p, c.c_ulong, c.POINTER(c.c_ulong), c.POINTER(c.c_ulong), c.POINTER(c.c_int), c.POINTER(c.c_int), c.POINTER(c.c_int), c.POINTER(c.c_int), c.POINTER(c.c_uint)]
x.XQueryPointer.restype = c.c_int
x.XCloseDisplay.argtypes = [c.c_void_p]
d = x.XOpenDisplay(None)
if not d:
    raise RuntimeError("XOpenDisplay failed")
try:
    root, child = c.c_ulong(), c.c_ulong()
    rx, ry, wx, wy, mask = c.c_int(), c.c_int(), c.c_int(), c.c_int(), c.c_uint()
    if not x.XQueryPointer(d, x.XDefaultRootWindow(d), c.byref(root), c.byref(child), c.byref(rx), c.byref(ry), c.byref(wx), c.byref(wy), c.byref(mask)):
        raise RuntimeError("XQueryPointer failed")
    print(rx.value, ry.value, "down" if mask.value & 256 else "up")
finally:
    x.XCloseDisplay(d)`
	want := "532 532 up"
	if down {
		want = "532 532 down"
	}
	var got string
	for attempt := 0; attempt < 8; attempt++ {
		got = browserFixtureXCommand(t, ctx, scope, credential, display, leaf, "/usr/bin/python3.12", "-I", "-S", "-c", probe)
		if got == want {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("X11 pointer state mismatch: got %q want %q", got, want)
}

// Read the physical X server key bitmap without injecting or releasing any
// input. The only observed key belongs to the fixed synthetic fixture.
func browserFixtureKeyState(t *testing.T, ctx context.Context, scope *browserRuntimeScope, credential *syscall.Credential, display, leaf string, down bool) {
	t.Helper()
	const probe = `import ctypes as c
x = c.CDLL("libX11.so.6")
x.XOpenDisplay.argtypes = [c.c_char_p]
x.XOpenDisplay.restype = c.c_void_p
x.XKeysymToKeycode.argtypes = [c.c_void_p, c.c_ulong]
x.XKeysymToKeycode.restype = c.c_ubyte
x.XQueryKeymap.argtypes = [c.c_void_p, c.c_void_p]
x.XQueryKeymap.restype = c.c_int
x.XCloseDisplay.argtypes = [c.c_void_p]
d = x.XOpenDisplay(None)
if not d:
    raise RuntimeError("XOpenDisplay failed")
try:
    code = x.XKeysymToKeycode(d, 0x61)
    if not code:
        raise RuntimeError("fixture key not mapped")
    keys = (c.c_ubyte * 32)()
    x.XQueryKeymap(d, keys)
    print("down" if keys[code // 8] & (1 << (code % 8)) else "up")
finally:
    x.XCloseDisplay(d)`
	want := "up"
	if down {
		want = "down"
	}
	var got string
	for attempt := 0; attempt < 8; attempt++ {
		got = browserFixtureXCommand(t, ctx, scope, credential, display, leaf, "/usr/bin/python3.12", "-I", "-S", "-c", probe)
		if got == want {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("X11 key state mismatch: got %q want %q", got, want)
}

// Reset only the isolated synthetic X display, after its input producer
// has been reaped and its gate has been permanently sealed. Check the
// complete core X11 key bitmap and every button representable by the RFB
// control policy. XSync confirms delivery on this trusted connection.
// Browser event queues are not proven empty by an X11 bitmap alone, so
// this fixture does not authorize reuse of the old gate or runtime.
func browserFixtureResetInput(t *testing.T, ctx context.Context, scope *browserRuntimeScope, credential *syscall.Credential, display, leaf string) {
	t.Helper()
	const probe = `import ctypes as c
x = c.CDLL("libX11.so.6")
xt = c.CDLL("libXtst.so.6")
x.XOpenDisplay.argtypes = [c.c_char_p]
x.XOpenDisplay.restype = c.c_void_p
x.XDefaultRootWindow.argtypes = [c.c_void_p]
x.XDefaultRootWindow.restype = c.c_ulong
x.XQueryKeymap.argtypes = [c.c_void_p, c.c_void_p]
x.XQueryKeymap.restype = c.c_int
x.XQueryPointer.argtypes = [c.c_void_p, c.c_ulong, c.POINTER(c.c_ulong), c.POINTER(c.c_ulong), c.POINTER(c.c_int), c.POINTER(c.c_int), c.POINTER(c.c_int), c.POINTER(c.c_int), c.POINTER(c.c_uint)]
x.XQueryPointer.restype = c.c_int
x.XSync.argtypes = [c.c_void_p, c.c_int]
x.XCloseDisplay.argtypes = [c.c_void_p]
xt.XTestFakeKeyEvent.argtypes = [c.c_void_p, c.c_uint, c.c_int, c.c_ulong]
xt.XTestFakeKeyEvent.restype = c.c_int
xt.XTestFakeButtonEvent.argtypes = [c.c_void_p, c.c_uint, c.c_int, c.c_ulong]
xt.XTestFakeButtonEvent.restype = c.c_int
d = x.XOpenDisplay(None)
if not d:
    raise RuntimeError("XOpenDisplay failed")
def state():
    keys = (c.c_ubyte * 32)()
    if not x.XQueryKeymap(d, keys):
        raise RuntimeError("XQueryKeymap failed")
    root, child = c.c_ulong(), c.c_ulong()
    rx, ry, wx, wy, mask = c.c_int(), c.c_int(), c.c_int(), c.c_int(), c.c_uint()
    if not x.XQueryPointer(d, x.XDefaultRootWindow(d), c.byref(root), c.byref(child), c.byref(rx), c.byref(ry), c.byref(wx), c.byref(wy), c.byref(mask)):
        raise RuntimeError("XQueryPointer failed")
    return keys, mask.value & 0x1f00
try:
    x.XSync(d, 0)
    keys, buttons = state()
    # Release only controls observed as physically held, never press any.
    for code in range(8, 256):
        if keys[code // 8] & (1 << (code % 8)):
            if not xt.XTestFakeKeyEvent(d, code, 0, 0):
                raise RuntimeError("key release failed")
    for button in range(1, 6):
        if buttons & (1 << (7 + button)):
            if not xt.XTestFakeButtonEvent(d, button, 0, 0):
                raise RuntimeError("button release failed")
    x.XSync(d, 0)
    keys, buttons = state()
    if any(keys) or buttons:
        raise RuntimeError("X11 input still held")
    print("clean")
finally:
    x.XCloseDisplay(d)`
	if got := browserFixtureXCommand(t, ctx, scope, credential, display, leaf, "/usr/bin/python3.12", "-I", "-S", "-c", probe); got != "clean" {
		t.Fatalf("fixture input reset not confirmed: %q", got)
	}
	t.Log("BROWSER_REAL_CONTROL_X11_INPUT_RESET_PASS")
}

// Mandatory real integration fixture, never a production VNC launcher.
// The display has already been verified against the owned desktop scope.
// Both VNC backends run under the same isolated UID and cgroup as the
// browser. The read-only backend inherits a connected socket; the manual
// backend uses a private Unix socket with verified peer credentials.
// The outer gate authenticates viewers. No screen data is persisted.
func verifyBrowserRealVNC(t *testing.T, ctx context.Context, scope *browserRuntimeScope, credential *syscall.Credential, in browserProfileRequest, grant browserProfileGrant, nodeToken string, check browserProfileChecker, display, leaf string, manual bool) {
	t.Helper()
	if os.Geteuid() != 0 || os.Getenv("BROWSEAI_REQUIRE_DESKTOP_TEST") != "1" ||
		!browserDesktopEnvironmentReady() || !trustedBrowserProgram("/usr/bin/x11vnc") ||
		!trustedBrowserProgram("/usr/bin/setpriv") || credential == nil {
		t.Fatal("isolated trusted VNC fixture required")
	}
	run, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	target := browserViewTarget{Claim: in, Grant: grant}
	sessions := &browserViewFixtureSessions{users: make(map[sessionDigest]principal)}
	service := sessionService{store: sessions}
	token, err := service.issueVerified(run, principal{tenantID: grant.Tenant, userID: "00000000-0000-4000-8000-000000008788", role: roleUser})
	if err != nil {
		t.Fatal("fixture session admission failed", err)
	}
	gate, err := newBrowserViewGate(target, sessions, func(ctx context.Context, _ principal, got browserViewTarget, control bool) error {
		if (control && !manual) || got != target {
			return errBrowserNode
		}
		current, err := check(ctx, in, nodeToken)
		if err != nil || current != grant {
			return errBrowserNode
		}
		return nil
	})
	if err != nil {
		t.Fatal("fixture view gate failed", err)
	}
	defer gate.stop()
	// Keep the inherited connected socket for stock x11vnc read-only
	// tests. Manual control uses a TigerVNC Unix-only endpoint in an
	// isolated tmpfs directory, never a client-provided network address.
	var backend net.Conn
	var fd *os.File
	var socketPath string
	var diagnostics browserDesktopFixtureLog
	program := "/usr/bin/x11vnc"
	var args []string
	if manual {
		program = "/usr/bin/X0tigervnc"
		if !trustedBrowserProgram(program) {
			t.Fatal("trusted TigerVNC fixture required")
		}
		dir, err := os.MkdirTemp("/tmp", "browseai-vnc-")
		if err != nil {
			t.Fatal("private VNC directory failed", err)
		}
		defer os.RemoveAll(dir)
		if err := os.Chown(dir, int(credential.Uid), int(credential.Gid)); err != nil {
			t.Fatal("private VNC directory ownership failed", err)
		}
		socketPath = filepath.Join(dir, "rfb.sock")
		// X0tigervnc 1.13.1 removes AcceptCutText and SendCutText
		// from its configuration; the RFB gate also rejects clipboard
		// requests. Disable both IP families and desktop resizing.
		args = []string{"-display", display, "-rfbport", "-1", "-rfbunixpath", socketPath,
			"-rfbunixmode", "0600", "-SecurityTypes", "None", "-MaxDisconnectionTime", "3",
			"-UseIPv4=0", "-UseIPv6=0", "-AcceptSetDesktopSize=0",
			"-AcceptKeyEvents=1", "-AcceptPointerEvents=1", "-UseSHM=0", "-CompareFB=0"}
	} else {
		backend, fd, err = browserFixtureVNCPair(run)
		if err != nil {
			t.Fatal("private VNC connection failed", err)
		}
		defer backend.Close()
		defer fd.Close()
		args = []string{"-inetd", "-nopw", "-norc", "-safer", "-nocmds", "-nosel", "-nobell",
			"-nocursor", "-noshm", "-noxdamage", "-rfbversion", "3.8", "-display", display,
			"-auth", filepath.Join(leaf, "Xauthority"), "-q", "-viewonly"}
	}
	cmd := exec.CommandContext(run, "/usr/bin/setpriv", append([]string{"--no-new-privs", "--inh-caps=-all", "--ambient-caps=-all", "--", program}, args...)...)
	cmd.Dir = "/"
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C.UTF-8", "HOME=" + leaf, "DISPLAY=" + display, "XAUTHORITY=" + filepath.Join(leaf, "Xauthority")}
	cmd.Stderr = &diagnostics
	if manual {
		cmd.Stdout = &diagnostics
	} else {
		cmd.Stdin, cmd.Stdout = fd, fd
	}
	defer func() {
		if t.Failed() {
			t.Logf("synthetic VNC diagnostics: %q", diagnostics.String())
		}
	}()
	cmd.WaitDelay = 2 * time.Second

	scope.mu.Lock()
	if scope.dir == nil || scope.stopConfirmed || !scope.supervised || scope.runtime == nil || scope.runtime.hold == nil ||
		scope.runtime.grant != grant || run.Err() != nil {
		scope.mu.Unlock()
		t.Fatal("desktop scope not live")
	}
	select {
	case <-scope.done:
		scope.mu.Unlock()
		t.Fatal("desktop exited before VNC launch")
	default:
	}
	current, err := check(run, in, nodeToken)
	if err != nil || current != grant || run.Err() != nil {
		scope.mu.Unlock()
		t.Fatal("VNC launch claim lost")
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Credential: credential, UseCgroupFD: true, CgroupFD: int(scope.dir.Fd())}
	err = cmd.Start()
	scope.mu.Unlock()
	if err != nil {
		t.Fatal("contained VNC launch failed", err)
	}
	if fd != nil {
		_ = fd.Close()
	}
	processDone := make(chan struct{})
	var processErr error
	go func() {
		processErr = cmd.Wait()
		close(processDone)
	}()
	defer func() {
		cancel()
		if backend != nil {
			_ = backend.Close()
		}
		<-processDone
	}()
	if manual {
		// Authenticate the actual Unix peer before accepting RFB bytes.
		for attempt := 0; attempt < 40; attempt++ {
			info, statErr := os.Lstat(socketPath)
			if statErr == nil {
				st, ok := info.Sys().(*syscall.Stat_t)
				if !ok || info.Mode().Type() != os.ModeSocket || info.Mode().Perm() != 0600 ||
					st.Uid != credential.Uid || st.Gid != credential.Gid {
					t.Fatal("unexpected TigerVNC socket ownership or mode")
				}
				conn, dialErr := net.DialTimeout("unix", socketPath, 100*time.Millisecond)
				if dialErr == nil {
					backend = conn
					break
				}
			}
			select {
			case <-processDone:
				t.Fatalf("TigerVNC exited before admission: %v", processErr)
			case <-run.Done():
				t.Fatal("TigerVNC admission cancelled")
			case <-time.After(50 * time.Millisecond):
			}
		}
		if backend == nil {
			t.Fatal("private TigerVNC endpoint unavailable")
		}
		raw, err := backend.(*net.UnixConn).SyscallConn()
		if err != nil {
			t.Fatal(err)
		}
		var peer *syscall.Ucred
		var peerErr error
		if err := raw.Control(func(fd uintptr) {
			peer, peerErr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
		}); err != nil || peerErr != nil || peer == nil || int(peer.Pid) != cmd.Process.Pid ||
			peer.Uid != credential.Uid || peer.Gid != credential.Gid {
			t.Fatal("TigerVNC peer identity mismatch")
		}
		t.Log("BROWSER_REAL_CONTROL_PRIVATE_UNIX_PEER_PASS")
	}

	client, front := net.Pipe()
	defer client.Close()
	var owner *browserViewConnection
	if manual {
		owner, err = gate.open(run, token)
		if err != nil || gate.acquireControl(run, owner) != nil {
			_ = front.Close()
			t.Fatal("fixture manual control approval failed")
		}
	}
	relayDone := make(chan struct{})
	go func() {
		defer close(relayDone)
		if manual {
			// Seal the gate once the relay drains. The caller must
			// still reap the input producer, verify X11 cleanup, and
			// retire the desktop; none of those is implied by EOF.
			defer gate.stop()
			_ = relayBrowserRFBMode(run, gate, owner, front, backend, true)
			return
		}
		_ = relayBrowserRFB(run, gate, token, front, backend)
	}()
	defer func() {
		cancel()
		_ = client.Close()
		_ = backend.Close()
		<-relayDone
	}()
	if err := client.SetDeadline(time.Now().Add(15 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if browserFixtureVNCHandshake(client) != nil {
		t.Fatalf("real VNC handshake failed: stderr=%q", diagnostics.String())
	}
	// Verify the actual executable and kernel security attributes after exec.
	proc := filepath.Join("/proc", strconv.Itoa(cmd.Process.Pid))
	trusted, err := os.Stat(program)
	actual, actualErr := os.Stat(filepath.Join(proc, "exe"))
	status, statusErr := os.ReadFile(filepath.Join(proc, "status"))
	if err != nil || actualErr != nil || !os.SameFile(trusted, actual) || statusErr != nil {
		t.Fatal("cannot identify real VNC process")
	}
	for _, expected := range []string{
		fmt.Sprintf("Uid:\t%d\t%d\t%d\t%d", credential.Uid, credential.Uid, credential.Uid, credential.Uid),
		fmt.Sprintf("Gid:\t%d\t%d\t%d\t%d", credential.Gid, credential.Gid, credential.Gid, credential.Gid),
		"NoNewPrivs:\t1", "CapEff:\t0000000000000000",
	} {
		if !strings.Contains(string(status), expected) {
			t.Fatal("VNC process security check failed:", expected)
		}
	}
	cgroup, err := os.ReadFile(filepath.Join(proc, "cgroup"))
	if err != nil || !strings.HasSuffix(string(cgroup), "/"+scope.name+"\n") {
		t.Fatal("VNC process escaped its owned browser scope")
	}
	browserFixtureExpectColor(t, client, [3]byte{0xac, 0x68, 0x12})
	if manual {
		t.Log("BROWSER_TIGERVNC_MANUAL_FIXTURE_ACTIVE")
		browserFixtureFocus(t, run, scope, credential, display, leaf)
		// Click a point in the already verified page region, not the
		// browser toolbar. The pixel oracle requires both press/release.
		if browserRFBWrite(client, []byte{5, 0, 2, 20, 2, 20}) != nil {
			t.Fatal("real VNC pointer move failed")
		}
		if browserRFBWrite(client, []byte{5, 1, 2, 20, 2, 20}) != nil {
			t.Fatal("real VNC pointer down failed")
		}
		browserFixturePointerState(t, run, scope, credential, display, leaf, true)
		t.Log("BROWSER_REAL_CONTROL_X11_POINTERDOWN_PASS")
		browserFixtureExpectColor(t, client, [3]byte{0x91, 0x54, 0x35})
		t.Log("BROWSER_REAL_CONTROL_POINTERDOWN_PASS")
		if browserRFBWrite(client, []byte{5, 0, 2, 20, 2, 20}) != nil {
			t.Fatal("real VNC pointer up failed")
		}
		// Continue requesting frames while the server processes input,
		// as a normal RFB viewer would. Require both independent
		// browser response and the released X11 button state.
		browserFixtureExpectColor(t, client, [3]byte{0x45, 0x78, 0x23})
		browserFixturePointerState(t, run, scope, credential, display, leaf, false)
		t.Log("BROWSER_REAL_CONTROL_X11_POINTERUP_PASS")
		t.Log("BROWSER_REAL_CONTROL_POINTER_PASS")
		browserFixtureKeyState(t, run, scope, credential, display, leaf, false)
		// Green also confirms that Chromium granted document focus.
		// Wait for independent framebuffer evidence of the actual keydown
		// before issuing keyup; never retry or synthesize DOM key events.
		if browserRFBWrite(client, []byte{4, 1, 0, 0, 0, 0, 0, 'a'}) != nil {
			t.Fatal("real VNC keydown write failed")
		}
		browserFixtureExpectColor(t, client, [3]byte{0x29, 0x7a, 0xbc})
		browserFixtureKeyState(t, run, scope, credential, display, leaf, true)
		t.Log("BROWSER_REAL_CONTROL_X11_KEYDOWN_PASS")
		t.Log("BROWSER_REAL_CONTROL_KEYDOWN_PASS")
		if browserRFBWrite(client, []byte{4, 0, 0, 0, 0, 0, 0, 'a'}) != nil {
			t.Fatal("real VNC keyup write failed")
		}
		browserFixtureExpectColor(t, client, [3]byte{0x71, 0x3b, 0xa2})
		browserFixtureKeyState(t, run, scope, credential, display, leaf, false)
		t.Log("BROWSER_REAL_CONTROL_X11_KEYUP_PASS")
		t.Log("BROWSER_REAL_CONTROL_KEYBOARD_PASS")

		// Simulate a disconnected human with a key and a button still
		// held. No client-side release is sent before logout.
		if browserRFBWrite(client, []byte{5, 1, 2, 20, 2, 20}) != nil ||
			browserRFBWrite(client, []byte{4, 1, 0, 0, 0, 0, 0, 'a'}) != nil {
			t.Fatal("real VNC held input write failed")
		}
		browserFixturePointerState(t, run, scope, credential, display, leaf, true)
		browserFixtureKeyState(t, run, scope, credential, display, leaf, true)
		t.Log("BROWSER_REAL_CONTROL_HELD_INPUT_BEFORE_REVOCATION_PASS")
	} else {
		t.Log("BROWSER_REAL_VNC_PIXELS_PASS")
	}
	if err := client.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := service.logout(run, token); err != nil {
		t.Fatal("fixture viewer logout failed", err)
	}
	var extra [1]byte
	if n, err := client.Read(extra[:]); n != 0 || err != io.EOF {
		t.Fatal("real VNC relay survived viewer revocation", err)
	}
	select {
	case <-relayDone:
	case <-run.Done():
		t.Fatal("real VNC relay did not drain")
	}
	select {
	case <-processDone:
		if processErr != nil {
			t.Fatalf("VNC process did not exit normally: %v stderr=%q", processErr, diagnostics.String())
		}
	case <-run.Done():
		t.Fatal("VNC process did not exit after viewer revocation")
	}
	if manual {
		// The relay has drained and the trusted producer has exited.
		// Never reopen this gate, including for a valid new session.
		gate.mu.Lock()
		sealed := gate.stopped && gate.controller == owner && owner.dead
		gate.mu.Unlock()
		if !sealed {
			t.Fatal("revoked controller was released before retirement")
		}
		nextToken, err := service.issueVerified(run, principal{tenantID: grant.Tenant, userID: "00000000-0000-4000-8000-000000008789", role: roleUser})
		if err != nil {
			t.Fatal("replacement fixture session failed", err)
		}
		if _, err := gate.open(run, nextToken); err == nil {
			t.Fatal("retired control gate admitted a replacement session")
		}
		if conn, err := net.DialTimeout("unix", socketPath, 100*time.Millisecond); err == nil {
			conn.Close()
			t.Fatal("retired VNC producer still accepts connections")
		}
		t.Log("BROWSER_REAL_CONTROL_PRODUCER_RETIRED_PASS")
		browserFixtureResetInput(t, run, scope, credential, display, leaf)
		browserFixturePointerState(t, run, scope, credential, display, leaf, false)
		browserFixtureKeyState(t, run, scope, credential, display, leaf, false)
		t.Log("BROWSER_REAL_CONTROL_REVOKED_GATE_SEALED_PASS")
		t.Log("BROWSER_REAL_CONTROL_REVOCATION_PASS")
	} else {
		t.Log("BROWSER_REAL_VNC_REVOCATION_PASS")
	}
}
