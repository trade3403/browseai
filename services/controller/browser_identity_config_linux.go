package main

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// Load an operator-provisioned snapshot from a private directory. The file
// is never created or modified by a browser worker.
func loadBrowserRuntimeMap(path string) (*browserRuntimeMap, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || path == "/" {
		return nil, errBrowserNode
	}
	parent, err := openPrivateProfileRoot(filepath.Dir(path))
	if err != nil {
		return nil, errBrowserNode
	}
	defer unix.Close(parent)
	fd, err := unix.Openat(parent, filepath.Base(path), unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, errBrowserNode
	}
	f := os.NewFile(uintptr(fd), "runtime-config")
	defer f.Close()
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFREG ||
		st.Mode&07777 != 0600 || st.Uid != uint32(os.Geteuid()) || st.Nlink != 1 ||
		st.Size <= 0 || st.Size > 65536 {
		return nil, errBrowserNode
	}
	r := &io.LimitedReader{R: f, N: 65537}
	d := json.NewDecoder(r)
	d.DisallowUnknownFields()
	var entries []browserRuntimeBinding
	if d.Decode(&entries) != nil || d.Decode(new(any)) != io.EOF || r.N <= 0 {
		return nil, errBrowserNode
	}
	return newBrowserRuntimeMap(entries)
}
