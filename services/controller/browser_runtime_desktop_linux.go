package main

import (
	"context"
	"io"
	"net"
	"path/filepath"

	"golang.org/x/sys/unix"
)

const browserDesktopTitle = "BrowseAI desktop fixture"
const browserDesktopChrome = "/opt/google/chrome/chrome"

// The initial desktop launcher is restricted to an empty synthetic profile
// and a fixed local data URL. It is not a production login or navigation API.
// Its caller must supply an isolated mount/network namespace and a trusted
// cgroup delegation. The additional gates reject ordinary host environments.
func browserDesktopEnvironmentReady() bool {
	interfaces, err := net.Interfaces()
	if err != nil || len(interfaces) != 1 || interfaces[0].Flags&net.FlagLoopback == 0 {
		return false
	}
	var fs unix.Statfs_t
	var st unix.Stat_t
	return unix.Statfs("/tmp", &fs) == nil && fs.Type == unix.TMPFS_MAGIC &&
		unix.Lstat("/tmp", &st) == nil && st.Uid == 0 &&
		st.Mode&unix.S_IFMT == unix.S_IFDIR && st.Mode&07777 == 01777
}

func browserDesktopPlan(runtimeRoot string, runtime *authorizedBrowserRuntime, identities *browserRuntimeMap) (string, []string, string, error) {
	if runtime == nil || runtime.dir == nil || runtime.hold == nil {
		return "", nil, "", errBrowserNode
	}
	// Reopen only through the existing trusted traversal and bind the path
	// to the exact descriptor retained by runtime admission.
	f, err := openBrowserRuntimeDir(runtimeRoot, runtime.grant, identities)
	if err != nil {
		return "", nil, "", errBrowserNode
	}
	defer f.Close()
	var held, reopened unix.Stat_t
	if unix.Fstat(int(runtime.dir.Fd()), &held) != nil ||
		unix.Fstat(int(f.Fd()), &reopened) != nil ||
		held.Dev != reopened.Dev || held.Ino != reopened.Ino {
		return "", nil, "", errBrowserNode
	}
	// Do not open a pre-existing Chrome profile or user-provided Xauthority.
	if _, err := f.Readdirnames(1); err != io.EOF {
		return "", nil, "", errBrowserNode
	}
	home := filepath.Join(runtimeRoot, runtime.grant.Tenant, runtime.grant.Profile)
	args := []string{
		"--auto-servernum",
		"--auth-file=" + filepath.Join(home, "Xauthority"),
		"--server-args=-screen 0 1536x864x24 -nolisten tcp -noreset",
		browserDesktopChrome,
		"--user-data-dir=" + filepath.Join(home, "chrome-profile"),
		"--ozone-platform=x11",
		"--window-size=1280,720",
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-background-networking",
		"--disable-component-update",
		"--disable-sync",
		"--disable-gpu",
		"--force-color-profile=srgb",
		"--disable-dev-shm-usage",
		"--enable-logging=stderr",
		// Use the native namespace sandbox rather than the setuid helper.
		"--disable-setuid-sandbox",
		"data:text/html,%3Ctitle%3EBrowseAI%20desktop%20fixture%3C%2Ftitle%3E%3Cstyle%3Ehtml%2Cbody%7Bbackground%3A%231268ac%3Bcolor%3Awhite%7Dbody%7Bmargin%3A0%3Bmin-height%3A100vh%3Boutline%3Anone%7D%3C%2Fstyle%3E%3Cbody%20tabindex%3D%220%22%3E%3Ch1%3EBrowseAI%3C%2Fh1%3E%3Cscript%3Elet%20down%3Dfalse%2Cclicked%3Dfalse%2Ckey%3Dfalse%3Bfunction%20paint(c)%7Bdocument.documentElement.style.backgroundColor%3Dc%3Bdocument.body.style.backgroundColor%3Dc%7Dfunction%20ready()%7Bif(clicked%26%26!key%26%26document.hasFocus()%26%26document.activeElement%3D%3D%3Ddocument.body)paint('%23237845')%7Ddocument.addEventListener('pointerdown'%2Ce%3D%3E%7Bif(e.isTrusted%26%26e.button%3D%3D%3D0)%7Bdown%3Dtrue%3Bpaint('%23355491')%7D%7D)%3Bdocument.addEventListener('pointerup'%2Ce%3D%3E%7Bif(e.isTrusted%26%26e.button%3D%3D%3D0%26%26down)%7Bdown%3Dfalse%3Bclicked%3Dtrue%3Bdocument.body.focus(%7BpreventScroll%3Atrue%7D)%3Bready()%7D%7D)%3Bwindow.addEventListener('focus'%2Cready)%3Bdocument.body.addEventListener('focus'%2Cready)%3Bdocument.addEventListener('keydown'%2Ce%3D%3E%7Bif(e.isTrusted%26%26clicked%26%26document.hasFocus()%26%26document.activeElement%3D%3D%3Ddocument.body%26%26e.key%3D%3D%3D'a'%26%26e.code%3D%3D%3D'KeyA'%26%26!e.repeat)%7Bkey%3Dtrue%3Bpaint('%23bc7a29')%7D%7D)%3Bdocument.addEventListener('keyup'%2Ce%3D%3E%7Bif(e.isTrusted%26%26key%26%26e.code%3D%3D%3D'KeyA'%26%26!e.repeat)%7Bkey%3Dfalse%3Bclicked%3Dfalse%3Bpaint('%23a23b71')%7D%7D)%3B%3C%2Fscript%3E%3C%2Fbody%3E",
	}
	return "/usr/bin/xvfb-run", args, home, nil
}

func (s *browserRuntimeScope) startDesktopPreview(ctx context.Context, in browserProfileRequest, token string, check browserProfileChecker, identities *browserRuntimeMap, runtimeRoot string, diagnostics io.Writer) error {
	if !browserDesktopEnvironmentReady() {
		return errBrowserNode
	}
	for _, path := range []string{browserDesktopChrome, "/usr/bin/Xvfb", "/usr/bin/xauth", "/usr/bin/xvfb-run"} {
		if !trustedBrowserProgram(path) {
			return errBrowserNode
		}
	}
	return s.startPreparedChild(ctx, in, token, check, identities, diagnostics, func(runtime *authorizedBrowserRuntime) (string, []string, string, error) {
		return browserDesktopPlan(runtimeRoot, runtime, identities)
	})
}
