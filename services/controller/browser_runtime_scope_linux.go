package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

// A newly allocated, never reused cgroup beneath a trusted controller-owned
// delegation. Ownership of the runtime hold transfers on success. The parent
// must not be manipulated by another controller. This does not launch a
// process or authorize moving processes into the scope.
type browserRuntimeScope struct {
	mu            sync.Mutex
	parent        *os.File
	dir           *os.File
	name          string
	runtime       *authorizedBrowserRuntime
	started       bool
	done          chan struct{}
	monitor       func(context.Context) error
	supervised    bool
	stopConfirmed bool
	launchTarget  browserViewTarget
	registry      *browserRuntimeRegistry
	entry         *browserRuntimeEntry
}

func browserScopeDirectory(fd int) bool {
	var st unix.Stat_t
	var fs unix.Statfs_t
	return unix.Fstat(fd, &st) == nil && st.Mode&unix.S_IFMT == unix.S_IFDIR &&
		st.Uid == uint32(os.Geteuid()) && st.Mode&0022 == 0 &&
		unix.Fstatfs(fd, &fs) == nil && fs.Type == unix.CGROUP2_SUPER_MAGIC
}

func openBrowserScopeControl(dir *os.File, name string, flags int) (*os.File, error) {
	if dir == nil || !browserScopeDirectory(int(dir.Fd())) {
		return nil, errBrowserNode
	}
	fd, err := unix.Openat(int(dir.Fd()), name, flags|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, errBrowserNode
	}
	var st unix.Stat_t
	var fs unix.Statfs_t
	if unix.Fstat(fd, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFREG ||
		st.Uid != uint32(os.Geteuid()) || st.Mode&0022 != 0 ||
		unix.Fstatfs(fd, &fs) != nil || fs.Type != unix.CGROUP2_SUPER_MAGIC {
		unix.Close(fd)
		return nil, errBrowserNode
	}
	return os.NewFile(uintptr(fd), name), nil
}

func newBrowserRuntimeScope(parent *os.File, runtime *authorizedBrowserRuntime) (*browserRuntimeScope, error) {
	if parent == nil || runtime == nil || runtime.hold == nil || runtime.dir == nil ||
		!validBrowserProfileGrant(runtime.grant) || !browserScopeDirectory(int(parent.Fd())) {
		return nil, errBrowserNode
	}
	// The cgroup v2 root lacks cgroup.events. Reject it and invalid parents.
	if _, err := readBrowserCgroupPopulated(parent); err != nil {
		return nil, errBrowserNode
	}
	fd, err := unix.FcntlInt(parent.Fd(), unix.F_DUPFD_CLOEXEC, 0)
	if err != nil {
		return nil, errBrowserNode
	}
	owned := os.NewFile(uintptr(fd), "scope-parent")
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		owned.Close()
		return nil, errBrowserNode
	}
	name := "browseai-" + hex.EncodeToString(nonce[:])
	if unix.Mkdirat(fd, name, 0700) != nil {
		owned.Close()
		return nil, errBrowserNode
	}
	ready := false
	defer func() {
		if !ready {
			_ = unix.Unlinkat(fd, name, unix.AT_REMOVEDIR)
			_ = owned.Close()
		}
	}()
	child, err := unix.Openat(fd, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, errBrowserNode
	}
	dir := os.NewFile(uintptr(child), "runtime-cgroup")
	defer func() {
		if !ready {
			_ = dir.Close()
		}
	}()
	if !browserScopeDirectory(child) {
		return nil, errBrowserNode
	}
	for _, name := range []string{"cgroup.procs", "cgroup.threads", "cgroup.kill"} {
		f, err := openBrowserScopeControl(dir, name, unix.O_WRONLY)
		if err != nil {
			return nil, errBrowserNode
		}
		if f.Close() != nil {
			return nil, errBrowserNode
		}
	}
	if populated, err := readBrowserCgroupPopulated(dir); err != nil || populated {
		return nil, errBrowserNode
	}
	ready = true
	return &browserRuntimeScope{parent: owned, dir: dir, name: name, runtime: runtime}, nil
}

// Stop only the scope allocated above, not an arbitrary PID or cgroup path.
// The future launcher must serialize admission with this operation, prohibit
// process escape, and retain this object until teardown is confirmed.
func (s *browserRuntimeScope) stop(ctx context.Context) error {
	if s == nil || ctx == nil {
		return errBrowserNode
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// Seal admission even when this stop attempt fails or is cancelled.
	s.started = true
	s.monitor = nil
	if s.entry != nil {
		if s.registry.stop(s.entry) != nil {
			return errBrowserNode
		}
	}
	if s.stopConfirmed {
		return nil
	}
	if s.runtime == nil || s.runtime.hold == nil || s.parent == nil || s.dir == nil || ctx.Err() != nil {
		return errBrowserNode
	}
	err := finishBrowserRuntimeStop(s.runtime, func() error {
		f, err := openBrowserScopeControl(s.dir, "cgroup.kill", unix.O_WRONLY)
		if err != nil {
			return errBrowserNode
		}
		n, writeErr := f.WriteString("1\n")
		closeErr := f.Close()
		if writeErr != nil || n != 2 || closeErr != nil {
			return errBrowserNode
		}
		if waitBrowserCgroupEmpty(ctx, s.dir) != nil || ctx.Err() != nil {
			return errBrowserNode
		}
		if s.done != nil {
			timer := time.NewTimer(3 * time.Second)
			defer timer.Stop()
			select {
			case <-s.done:
			case <-ctx.Done():
				return errBrowserNode
			case <-timer.C:
				return errBrowserNode
			}
		}
		if ctx.Err() != nil {
			return errBrowserNode
		}
		var opened, named unix.Stat_t
		if unix.Fstat(int(s.dir.Fd()), &opened) != nil ||
			unix.Fstatat(int(s.parent.Fd()), s.name, &named, unix.AT_SYMLINK_NOFOLLOW) != nil ||
			opened.Dev != named.Dev || opened.Ino != named.Ino || named.Mode&unix.S_IFMT != unix.S_IFDIR {
			return errBrowserNode
		}
		// Kernel removal is the final gate: a new member or a surviving
		// child cgroup prevents removal. Never release on an empty sample alone.
		if unix.Unlinkat(int(s.parent.Fd()), s.name, unix.AT_REMOVEDIR) != nil {
			return errBrowserNode
		}
		_ = s.dir.Close()
		_ = s.parent.Close()
		s.dir, s.parent = nil, nil
		return nil
	})
	if err == nil {
		s.stopConfirmed = true
	}
	return err
}

// Private sequencing seam: only the owned scope's successful removal may
// supply confirmation in production. Errors leave both runtime handles held.
func finishBrowserRuntimeStop(runtime *authorizedBrowserRuntime, confirm func() error) error {
	if runtime == nil || runtime.hold == nil || runtime.dir == nil || confirm == nil {
		return errBrowserNode
	}
	if confirm() != nil {
		return errBrowserNode
	}
	return runtime.close()
}
