package main

import (
	"context"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// Only a root-owned executable beneath a root-owned, non-writable path
// is eligible. No symlinks, privileged mode bits or tenant executables.
func trustedBrowserProgram(path string) bool {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || path == "/" {
		return false
	}
	parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
	current := "/"
	for i, part := range parts {
		current = filepath.Join(current, part)
		var st unix.Stat_t
		if unix.Lstat(current, &st) != nil || st.Uid != 0 || st.Mode&0022 != 0 {
			return false
		}
		if i == len(parts)-1 {
			return st.Mode&unix.S_IFMT == unix.S_IFREG && st.Mode&0111 != 0 && st.Mode&06000 == 0
		}
		if st.Mode&unix.S_IFMT != unix.S_IFDIR {
			return false
		}
	}
	return false
}

// Internal launch primitive. Program and arguments must be constructed by a
// reviewed node launcher, never taken from an HTTP request or tenant input.
// No arbitrary command API is exposed. Only a fresh scope can start a child.
// Kernel clone3 places the process into the cgroup before userspace executes;
// do not fall back to starting outside and migrating the PID afterwards.
func (s *browserRuntimeScope) startTrustedChild(ctx context.Context, in browserProfileRequest, token string, check browserProfileChecker, identities *browserRuntimeMap, program string, args []string) error {
	return s.startPreparedChild(ctx, in, token, check, identities, nil, func(*authorizedBrowserRuntime) (string, []string, string, error) {
		return program, args, "/nonexistent", nil
	})
}

// Resolve the launch plan while holding the same mutex as scope teardown.
func (s *browserRuntimeScope) startPreparedChild(ctx context.Context, in browserProfileRequest, token string, check browserProfileChecker, identities *browserRuntimeMap, diagnostics io.Writer, prepare func(*authorizedBrowserRuntime) (string, []string, string, error)) error {
	if s == nil || ctx == nil || check == nil || prepare == nil || !validBrowserProfileRequest(in) ||
		!trustedBrowserProgram("/usr/bin/setpriv") {
		return errBrowserNode
	}
	if _, err := browserCredentialDigest(token); err != nil {
		return errBrowserNode
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.started || s.runtime == nil || s.runtime.hold == nil || s.runtime.dir == nil ||
		s.parent == nil || s.dir == nil || ctx.Err() != nil {
		return errBrowserNode
	}
	id, err := identities.resolve(s.runtime.grant)
	if err != nil {
		return errBrowserNode
	}
	credential, err := browserRuntimeCredential(id)
	if err != nil {
		return errBrowserNode
	}
	var st unix.Stat_t
	if unix.Fstat(int(s.runtime.dir.Fd()), &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFDIR ||
		st.Uid != id.UID || st.Gid != id.GID || st.Mode&07777 != 0700 ||
		!browserRuntimeNoACL(int(s.runtime.dir.Fd())) {
		return errBrowserNode
	}
	if populated, err := readBrowserCgroupPopulated(s.dir); err != nil || populated {
		return errBrowserNode
	}
	grant, err := check(ctx, in, token)
	if err != nil || grant != s.runtime.grant || ctx.Err() != nil {
		return errBrowserNode
	}
	program, args, home, err := prepare(s.runtime)
	if err != nil || !trustedBrowserProgram(program) || ctx.Err() != nil {
		return errBrowserNode
	}
	s.started = true
	command := append([]string{"--no-new-privs", "--inh-caps=-all", "--ambient-caps=-all", "--", program}, args...)
	cmd := exec.Command("/usr/bin/setpriv", command...)
	cmd.Dir = "/"
	if diagnostics != nil {
		cmd.Stderr = diagnostics
		cmd.WaitDelay = 2 * time.Second
	}
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C.UTF-8", "HOME=" + home}
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Credential:  credential,
		UseCgroupFD: true,
		CgroupFD:    int(s.dir.Fd()),
	}
	if err := cmd.Start(); err != nil {
		// A failed start is not an excuse to release the profile.
		return errBrowserNode
	}
	done := make(chan struct{})
	s.done = done
	s.launchTarget = browserViewTarget{Claim: in, Grant: grant}
	// Bind the exact claim used for launch, never a later caller's claim.
	s.monitor = func(monitorCtx context.Context) error {
		return monitorBrowserRuntimeClaim(monitorCtx, in, token, grant, check, time.Second)
	}
	go func() {
		_ = cmd.Wait()
		close(done)
	}()
	return nil
}
