package main

import (
	"crypto/rand"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// Provision a fresh key at a new operator-selected path. Never replace an
// existing key. A failed durable write requires operator reconciliation.
func provisionBrowserProfileKey(path string) error {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || path == "/" {
		return errBrowserNode
	}
	parent, err := openPrivateProfileRoot(filepath.Dir(path))
	if err != nil {
		return errBrowserNode
	}
	defer unix.Close(parent)
	if !browserRuntimeNoACL(parent) {
		return errBrowserNode
	}
	key := make([]byte, 32)
	defer clear(key)
	if _, err := rand.Read(key); err != nil {
		return errBrowserNode
	}
	fd, err := unix.Openat(parent, filepath.Base(path), unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return errBrowserNode
	}
	defer unix.Close(fd)
	if unix.Fchmod(fd, 0600) != nil || !browserRuntimeNoACL(fd) {
		return errBrowserNode
	}
	for offset := 0; offset < len(key); {
		n, err := unix.Write(fd, key[offset:])
		if err == unix.EINTR {
			continue
		}
		if err != nil || n <= 0 {
			return errBrowserNode
		}
		offset += n
	}
	if unix.Fsync(fd) != nil || unix.Fsync(parent) != nil {
		return errBrowserNode
	}
	return nil
}
