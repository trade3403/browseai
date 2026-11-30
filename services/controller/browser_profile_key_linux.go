package main

import (
	"path/filepath"

	"golang.org/x/sys/unix"
)

// Read an operator-provisioned raw 256-bit key from a private directory.
// The key must not be stored inside a browser-writable runtime directory.
func loadBrowserProfileKey(path string) ([]byte, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || path == "/" {
		return nil, errBrowserNode
	}
	parent, err := openPrivateProfileRoot(filepath.Dir(path))
	if err != nil {
		return nil, errBrowserNode
	}
	defer unix.Close(parent)
	if !browserRuntimeNoACL(parent) {
		return nil, errBrowserNode
	}
	fd, err := unix.Openat(parent, filepath.Base(path), unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, errBrowserNode
	}
	defer unix.Close(fd)
	var st unix.Stat_t
	var owner unix.Stat_t
	if unix.Fstat(parent, &owner) != nil || unix.Fstat(fd, &st) != nil ||
		st.Uid != owner.Uid || st.Mode&unix.S_IFMT != unix.S_IFREG ||
		st.Mode&07777 != 0600 || st.Nlink != 1 || st.Size != 32 || !browserRuntimeNoACL(fd) {
		return nil, errBrowserNode
	}
	key := make([]byte, 32)
	for offset := 0; offset < len(key); {
		n, err := unix.Read(fd, key[offset:])
		if err == unix.EINTR {
			continue
		}
		if err != nil || n <= 0 {
			clear(key)
			return nil, errBrowserNode
		}
		offset += n
	}
	var extra [1]byte
	n, err := unix.Read(fd, extra[:])
	if n != 0 || err != nil {
		clear(key)
		return nil, errBrowserNode
	}
	var after unix.Stat_t
	if unix.Fstat(fd, &after) != nil || after.Uid != st.Uid || after.Mode != st.Mode || after.Nlink != st.Nlink || after.Size != st.Size || after.Mtim != st.Mtim || after.Ctim != st.Ctim {
		clear(key)
		return nil, errBrowserNode
	}
	return key, nil
}
