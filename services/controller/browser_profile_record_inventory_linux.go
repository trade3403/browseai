package main

import (
	"io"
	"os"
	"sort"
	"strings"

	"golang.org/x/sys/unix"
)

// Inventory only. Unreferenced means absent from the supplied references,
// not absent from database history. Never use this report to delete files.
// The operator must quiesce all writers to these directories first.
type browserRecordInventory struct {
	Unreferenced []string
	Pending      []string
	Unexpected   []string
}

func inspectBrowserRecordFiles(root string, refs []browserProfileRecordRef, limit int) (browserRecordInventory, error) {
	var out browserRecordInventory
	if limit < 1 || limit > 4096 || len(refs) > 4096 {
		return out, errBrowserNode
	}
	known := make(map[string]bool, len(refs))
	for _, ref := range refs {
		if !validBrowserProfileGrant(ref.Grant) || ref.Generation == 0 || !validBrowserRecordID(ref.ID) || ref.Digest == ([32]byte{}) {
			return out, errBrowserNode
		}
		known[ref.ID] = true
	}
	fd, err := openPrivateProfileRoot(root)
	if err != nil {
		return out, errBrowserNode
	}
	f := os.NewFile(uintptr(fd), "record-inventory")
	defer f.Close()
	if !browserRuntimeNoACL(fd) {
		return out, errBrowserNode
	}
	names, err := f.Readdirnames(limit + 1)
	if (err != nil && err != io.EOF) || len(names) > limit {
		return out, errBrowserNode
	}
	sort.Strings(names)
	for _, name := range names {
		id := strings.TrimPrefix(name, "record-")
		pending := strings.TrimPrefix(name, ".pending-")
		var st unix.Stat_t
		if unix.Fstatat(fd, name, &st, unix.AT_SYMLINK_NOFOLLOW) != nil {
			return browserRecordInventory{}, errBrowserNode
		}
		if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Uid != uint32(os.Geteuid()) ||
			st.Mode&07777 != 0600 || st.Nlink != 1 {
			out.Unexpected = append(out.Unexpected, name)
			continue
		}
		switch {
		case id != name && validBrowserRecordID(id):
			if !known[id] {
				out.Unreferenced = append(out.Unreferenced, id)
			}
		case pending != name && validBrowserRecordID(pending):
			out.Pending = append(out.Pending, pending)
		default:
			out.Unexpected = append(out.Unexpected, name)
		}
	}
	return out, nil
}
