package main

import (
	"context"
	"io"
	"os"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// cgroup.events reports whether the cgroup or any descendant contains live
// processes. A leader PID or a successful signal is not a stop proof.
func parseBrowserCgroupPopulated(raw string) (bool, error) {
	if len(raw) == 0 || len(raw) > 4096 || !strings.HasSuffix(raw, "\n") {
		return false, errBrowserNode
	}
	found, populated := false, false
	seen := make(map[string]bool)
	for _, line := range strings.Split(strings.TrimSuffix(raw, "\n"), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 || seen[fields[0]] {
			return false, errBrowserNode
		}
		seen[fields[0]] = true
		for _, c := range fields[1] {
			if c < '0' || c > '9' {
				return false, errBrowserNode
			}
		}
		if fields[0] == "populated" {
			if fields[1] != "0" && fields[1] != "1" {
				return false, errBrowserNode
			}
			found, populated = true, fields[1] == "1"
		}
	}
	if !found {
		return false, errBrowserNode
	}
	return populated, nil
}

// Read through the retained directory descriptor, never a mutable path.
// The caller must own the exact non-reusable runtime cgroup and prevent
// further process admission; this observation does not establish that binding.
func readBrowserCgroupPopulated(dir *os.File) (bool, error) {
	if dir == nil {
		return false, errBrowserNode
	}
	info, err := dir.Stat()
	if err != nil || !info.IsDir() {
		return false, errBrowserNode
	}
	var fs unix.Statfs_t
	if unix.Fstatfs(int(dir.Fd()), &fs) != nil || fs.Type != unix.CGROUP2_SUPER_MAGIC {
		return false, errBrowserNode
	}
	fd, err := unix.Openat(int(dir.Fd()), "cgroup.events", unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return false, errBrowserNode
	}
	file := os.NewFile(uintptr(fd), "cgroup.events")
	defer file.Close()
	info, err = file.Stat()
	if err != nil || !info.Mode().IsRegular() || unix.Fstatfs(fd, &fs) != nil || fs.Type != unix.CGROUP2_SUPER_MAGIC {
		return false, errBrowserNode
	}
	raw, err := io.ReadAll(io.LimitReader(file, 4097))
	if err != nil {
		return false, errBrowserNode
	}
	return parseBrowserCgroupPopulated(string(raw))
}

// Bound the observation period. Failure, cancellation and unreadable state
// are not evidence of exit. No lock is released and no signal is sent here.
func waitBrowserCgroupEmpty(ctx context.Context, dir *os.File) error {
	return waitBrowserCgroupEmptyWithProbe(ctx, func() (bool, error) {
		return readBrowserCgroupPopulated(dir)
	})
}

func waitBrowserCgroupEmptyWithProbe(ctx context.Context, probe func() (bool, error)) error {
	if ctx == nil || probe == nil {
		return errBrowserNode
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		if ctx.Err() != nil {
			return errBrowserNode
		}
		populated, err := probe()
		if err != nil || ctx.Err() != nil {
			return errBrowserNode
		}
		if !populated {
			return nil
		}
		select {
		case <-ctx.Done():
			return errBrowserNode
		case <-ticker.C:
		}
	}
}
