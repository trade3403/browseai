package main

import (
	"archive/tar"
	"bytes"
	"context"
	"io"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

// Capture only a quiescent profile under its exclusive hold. The caller must
// independently establish that no process of the mapped UID remains alive.
// Never follow links or silently omit unsupported files. This bounded format
// is not yet intended for arbitrary-size production Chrome profiles.
func captureBrowserSnapshot(ctx context.Context, runtime *authorizedBrowserRuntime, identities *browserRuntimeMap) ([]byte, error) {
	if ctx == nil || ctx.Err() != nil || runtime == nil || runtime.hold == nil || runtime.dir == nil {
		return nil, errBrowserNode
	}
	id, err := identities.resolve(runtime.grant)
	if err != nil {
		return nil, errBrowserNode
	}
	fd, err := unix.Openat(int(runtime.dir.Fd()), "chrome-profile", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, errBrowserNode
	}
	root := os.NewFile(uintptr(fd), "snapshot-root")
	defer root.Close()
	var buf bytes.Buffer
	w := tar.NewWriter(&buf)
	count := 0
	if captureBrowserSnapshotDir(ctx, root, "", id, w, &buf, &count, 0) != nil || count == 0 ||
		w.Close() != nil || buf.Len() > browserProfileCipherLimit || ctx.Err() != nil {
		clear(buf.Bytes())
		return nil, errBrowserNode
	}
	raw := buf.Bytes()
	items, err := decodeBrowserSnapshot(raw)
	if err != nil {
		clear(raw)
		return nil, errBrowserNode
	}
	clearBrowserSnapshot(items)
	return raw, nil
}

func captureBrowserSnapshotDir(ctx context.Context, dir *os.File, prefix string, id browserRuntimeIdentity, w *tar.Writer, buf *bytes.Buffer, count *int, depth int) error {
	var before unix.Stat_t
	fd := int(dir.Fd())
	if depth > 64 || unix.Fstat(fd, &before) != nil || before.Mode&unix.S_IFMT != unix.S_IFDIR ||
		before.Uid != id.UID || before.Gid != id.GID || before.Mode&07777 != 0700 || !browserRuntimeNoACL(fd) {
		return errBrowserNode
	}
	names, err := dir.Readdirnames(4097)
	if err != nil && err != io.EOF || len(names) > 4096 {
		return errBrowserNode
	}
	for _, name := range names {
		if ctx.Err() != nil || *count >= 4096 || name == "." || name == ".." ||
			strings.ContainsAny(name, "/\\\x00") || len(prefix+name) > 1024 {
			return errBrowserNode
		}
		if err := captureBrowserSnapshotEntry(ctx, fd, name, prefix, id, w, buf, count, depth); err != nil {
			return err
		}
	}
	var after unix.Stat_t
	if unix.Fstat(fd, &after) != nil || before.Mtim != after.Mtim || before.Ctim != after.Ctim {
		return errBrowserNode
	}
	return nil
}

func captureBrowserSnapshotEntry(ctx context.Context, parent int, name, prefix string, id browserRuntimeIdentity, w *tar.Writer, buf *bytes.Buffer, count *int, depth int) error {
	var st unix.Stat_t
	if unix.Fstatat(parent, name, &st, unix.AT_SYMLINK_NOFOLLOW) != nil || st.Uid != id.UID || st.Gid != id.GID {
		return errBrowserNode
	}
	isDir := st.Mode&unix.S_IFMT == unix.S_IFDIR
	flags := unix.O_RDONLY | unix.O_NOFOLLOW | unix.O_CLOEXEC | unix.O_NONBLOCK
	if isDir {
		flags |= unix.O_DIRECTORY
	} else if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 || st.Size < 0 || st.Size > browserProfileCipherLimit {
		return errBrowserNode
	}
	fd, err := unix.Openat(parent, name, flags, 0)
	if err != nil {
		return errBrowserNode
	}
	f := os.NewFile(uintptr(fd), "snapshot-entry")
	defer f.Close()
	var opened unix.Stat_t
	if unix.Fstat(fd, &opened) != nil || opened.Dev != st.Dev || opened.Ino != st.Ino || opened.Mode != st.Mode ||
		opened.Uid != st.Uid || opened.Gid != st.Gid || opened.Nlink != st.Nlink || opened.Size != st.Size ||
		opened.Mtim != st.Mtim || opened.Ctim != st.Ctim || !browserRuntimeNoACL(fd) {
		return errBrowserNode
	}
	// Reserve bounded tar framing overhead before writing any entry.
	if int64(buf.Len())+st.Size+4096 > browserProfileCipherLimit {
		return errBrowserNode
	}
	*count = *count + 1
	h := &tar.Header{Name: prefix + name, Mode: 0600, Typeflag: tar.TypeReg, Size: st.Size}
	if isDir {
		h.Name += "/"
		h.Mode, h.Typeflag, h.Size = 0700, tar.TypeDir, 0
	} else if st.Mode&07777 != 0600 {
		return errBrowserNode
	}
	if w.WriteHeader(h) != nil {
		return errBrowserNode
	}
	if isDir {
		return captureBrowserSnapshotDir(ctx, f, h.Name, id, w, buf, count, depth+1)
	}
	if n, err := io.CopyN(w, f, st.Size); err != nil || n != st.Size {
		return errBrowserNode
	}
	var after unix.Stat_t
	if unix.Fstat(fd, &after) != nil || after.Size != st.Size || after.Mtim != st.Mtim || after.Ctim != st.Ctim {
		return errBrowserNode
	}
	return nil
}
