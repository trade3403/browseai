package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"path"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// Restore only into an exclusively held, offline runtime directory. The
// operator must ensure no process of the mapped UID is alive during restore.
// The destination must be absent; existing profiles are never overwritten.
// A failed restore leaves no published partial profile. If directory fsync
// fails after rename, the result is ambiguous and launch must be refused.
func restoreBrowserSnapshot(ctx context.Context, runtime *authorizedBrowserRuntime, identities *browserRuntimeMap, raw []byte) error {
	if ctx == nil || ctx.Err() != nil || runtime == nil || runtime.hold == nil || runtime.dir == nil {
		return errBrowserNode
	}
	id, err := identities.resolve(runtime.grant)
	if err != nil {
		return errBrowserNode
	}
	files, err := decodeBrowserSnapshot(raw)
	if err != nil {
		return errBrowserNode
	}
	defer clearBrowserSnapshot(files)
	root := int(runtime.dir.Fd())
	var st unix.Stat_t
	if unix.Fstat(root, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFDIR ||
		st.Uid != id.UID || st.Gid != id.GID || st.Mode&07777 != 0700 || !browserRuntimeNoACL(root) {
		return errBrowserNode
	}
	if err := unix.Fstatat(root, "chrome-profile", &st, unix.AT_SYMLINK_NOFOLLOW); err != unix.ENOENT {
		return errBrowserNode
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return errBrowserNode
	}
	stage := ".restore-" + hex.EncodeToString(nonce[:])
	if unix.Mkdirat(root, stage, 0700) != nil {
		return errBrowserNode
	}
	published := false
	defer func() {
		if !published {
			// Only this invocation's randomly named tree is removed.
			_ = os.RemoveAll("/proc/self/fd/" + strconv.Itoa(root) + "/" + stage)
		}
	}()
	fd, err := unix.Openat(root, stage, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return errBrowserNode
	}
	defer unix.Close(fd)
	if !browserRuntimeNoACL(fd) {
		return errBrowserNode
	}
	for _, item := range files {
		if ctx.Err() != nil || writeBrowserSnapshotItem(fd, item, id) != nil {
			return errBrowserNode
		}
	}
	if unix.Fchown(fd, int(id.UID), int(id.GID)) != nil || unix.Fchmod(fd, 0700) != nil ||
		unix.Fsync(fd) != nil || ctx.Err() != nil {
		return errBrowserNode
	}
	if unix.Renameat2(root, stage, root, "chrome-profile", unix.RENAME_NOREPLACE) != nil {
		return errBrowserNode
	}
	published = true
	if unix.Fsync(root) != nil {
		return errBrowserNode
	}
	return nil
}

func writeBrowserSnapshotItem(root int, item browserSnapshotFile, id browserRuntimeIdentity) error {
	parent := root
	var opened []int
	defer func() {
		for _, fd := range opened {
			_ = unix.Close(fd)
		}
	}()
	if dir := path.Dir(item.name); dir != "." {
		for _, part := range strings.Split(dir, "/") {
			fd, err := unix.Openat(parent, part, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
			if err != nil {
				return errBrowserNode
			}
			opened = append(opened, fd)
			parent = fd
		}
	}
	name := path.Base(item.name)
	flags := unix.O_WRONLY | unix.O_CREAT | unix.O_EXCL | unix.O_NOFOLLOW | unix.O_CLOEXEC
	mode := uint32(0600)
	if item.dir {
		if unix.Mkdirat(parent, name, 0700) != nil {
			return errBrowserNode
		}
		flags = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC
		mode = 0700
	}
	fd, err := unix.Openat(parent, name, flags, mode)
	if err != nil {
		return errBrowserNode
	}
	f := os.NewFile(uintptr(fd), "snapshot-item")
	defer f.Close()
	if !browserRuntimeNoACL(fd) || unix.Fchown(fd, int(id.UID), int(id.GID)) != nil || unix.Fchmod(fd, mode) != nil {
		return errBrowserNode
	}
	if !item.dir {
		n, err := f.Write(item.data)
		if err != nil || n != len(item.data) {
			return errBrowserNode
		}
	}
	if f.Sync() != nil || unix.Fsync(parent) != nil {
		return errBrowserNode
	}
	return nil
}
