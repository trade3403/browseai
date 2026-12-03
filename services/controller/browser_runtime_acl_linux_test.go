package main

import (
	"encoding/binary"
	"os"
	"testing"

	"golang.org/x/sys/unix"
)

func TestBrowserRuntimeACL(t *testing.T) {
	dir := t.TempDir()
	f, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	fd := int(f.Fd())
	if !browserRuntimeNoACL(fd) {
		t.Fatal("plain directory rejected")
	}
	if browserRuntimeNoACL(-1) {
		t.Fatal("invalid descriptor accepted")
	}
	// Linux POSIX ACL xattr version 2, with a named user and a mask.
	raw := make([]byte, 4+5*8)
	binary.LittleEndian.PutUint32(raw, 2)
	tags := []uint16{1, 2, 4, 16, 32}
	perms := []uint16{7, 5, 0, 5, 0}
	for i, tag := range tags {
		offset := 4 + i*8
		binary.LittleEndian.PutUint16(raw[offset:], tag)
		binary.LittleEndian.PutUint16(raw[offset+2:], perms[i])
		id := ^uint32(0)
		if tag == 2 {
			// Use a mapped identity so the fixture also works in a
			// single-UID user namespace. A named ACL entry still
			// requires rejection, even when it names the owner.
			id = uint32(os.Geteuid())
		}
		binary.LittleEndian.PutUint32(raw[offset+4:], id)
	}
	for _, name := range []string{"system.posix_acl_access", "system.posix_acl_default"} {
		if err := unix.Fsetxattr(fd, name, raw, 0); err != nil {
			t.Fatalf("ACL fixture unavailable: %v", err)
		}
		if browserRuntimeNoACL(fd) {
			t.Fatalf("ACL accepted: %s", name)
		}
		if err := unix.Fremovexattr(fd, name); err != nil {
			t.Fatal(err)
		}
		if !browserRuntimeNoACL(fd) {
			t.Fatal("removed ACL still rejected")
		}
	}
}
