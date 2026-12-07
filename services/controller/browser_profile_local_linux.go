package main

import (
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// A descriptor-backed local hold. The lock inode must never be unlinked
// during operation. No browser is launched by this primitive.
type browserProfileHold struct {
	dir  *os.File
	lock *os.File
}

func openPrivateProfileRoot(path string) (int, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || path == "/" {
		return -1, errBrowserNode
	}
	fd, err := unix.Open("/", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, errBrowserNode
	}
	uid := uint32(os.Geteuid())
	for _, part := range strings.Split(strings.TrimPrefix(path, "/"), "/") {
		var st unix.Stat_t
		if unix.Fstat(fd, &st) != nil || (st.Uid != 0 && st.Uid != uid) ||
			(st.Mode&0022 != 0 && st.Mode&unix.S_ISVTX == 0) {
			unix.Close(fd)
			return -1, errBrowserNode
		}
		next, err := unix.Openat(fd, part, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		unix.Close(fd)
		if err != nil {
			return -1, errBrowserNode
		}
		fd = next
	}
	if !privateProfileDir(fd) {
		unix.Close(fd)
		return -1, errBrowserNode
	}
	return fd, nil
}

func privateProfileDir(fd int) bool {
	var st unix.Stat_t
	return unix.Fstat(fd, &st) == nil && st.Uid == uint32(os.Geteuid()) && st.Mode&07777 == 0700
}

func openProfileChild(parent int, name string) (int, error) {
	if err := unix.Mkdirat(parent, name, 0700); err != nil && err != unix.EEXIST {
		return -1, errBrowserNode
	}
	fd, err := unix.Openat(parent, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, errBrowserNode
	}
	if !privateProfileDir(fd) {
		unix.Close(fd)
		return -1, errBrowserNode
	}
	return fd, nil
}

func acquireBrowserProfile(root, tenant, profile string) (*browserProfileHold, error) {
	if !resourceUUID.MatchString(tenant) || !resourceUUID.MatchString(profile) ||
		tenant != strings.ToLower(tenant) || profile != strings.ToLower(profile) {
		return nil, errBrowserNode
	}
	rootFD, err := openPrivateProfileRoot(root)
	if err != nil {
		return nil, err
	}
	defer unix.Close(rootFD)
	tenantFD, err := openProfileChild(rootFD, tenant)
	if err != nil {
		return nil, err
	}
	defer unix.Close(tenantFD)
	dirFD, err := openProfileChild(tenantFD, profile)
	if err != nil {
		return nil, err
	}
	// Open the persistent lock without truncating it or following symlinks.
	lockFD, err := unix.Openat(dirFD, ".browseai.lock", unix.O_RDWR|unix.O_CREAT|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0600)
	if err != nil {
		unix.Close(dirFD)
		return nil, errBrowserNode
	}
	var st unix.Stat_t
	if unix.Fstat(lockFD, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFREG ||
		st.Mode&07777 != 0600 || st.Uid != uint32(os.Geteuid()) || st.Nlink != 1 ||
		unix.Flock(lockFD, unix.LOCK_EX|unix.LOCK_NB) != nil {
		unix.Close(lockFD)
		unix.Close(dirFD)
		return nil, errBrowserNode
	}
	return &browserProfileHold{dir: os.NewFile(uintptr(dirFD), "profile"), lock: os.NewFile(uintptr(lockFD), "profile-lock")}, nil
}

// Call only after all users of the local directory have stopped.
func (h *browserProfileHold) close() error {
	if h == nil || h.lock == nil || h.dir == nil {
		return errBrowserNode
	}
	dirErr := h.dir.Close()
	lockErr := h.lock.Close()
	h.dir, h.lock = nil, nil
	if dirErr != nil || lockErr != nil {
		return errBrowserNode
	}
	return nil
}
