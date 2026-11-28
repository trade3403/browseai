package main

import (
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// Walk directory descriptors, never following symlinks. Ancestors must be
// owned by root or the operator; shared writable ancestors must be sticky.
func openBrowserCredentialFile(path string) (*os.File, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || path == "/" {
		return nil, errBrowserNode
	}
	parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
	fd, err := unix.Open("/", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, errBrowserNode
	}
	defer func() { unix.Close(fd) }()
	uid := uint32(os.Geteuid())
	for i := 0; i < len(parts); i++ {
		var st unix.Stat_t
		if unix.Fstat(fd, &st) != nil || (st.Uid != 0 && st.Uid != uid) {
			return nil, errBrowserNode
		}
		if i == len(parts)-1 {
			if st.Uid != uid || st.Mode&0777 != 0700 {
				return nil, errBrowserNode
			}
			child, err := unix.Openat(fd, parts[i], unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
			if err != nil {
				return nil, errBrowserNode
			}
			f := os.NewFile(uintptr(child), path)
			if f.Chmod(0600) != nil {
				f.Close()
				return nil, errBrowserNode
			}
			return f, nil
		}
		if st.Mode&0022 != 0 && st.Mode&unix.S_ISVTX == 0 {
			return nil, errBrowserNode
		}
		next, err := unix.Openat(fd, parts[i], unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if err != nil {
			return nil, errBrowserNode
		}
		unix.Close(fd)
		fd = next
	}
	return nil, errBrowserNode
}
