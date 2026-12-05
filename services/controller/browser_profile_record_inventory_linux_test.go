package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBrowserRecordFileInventory(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	const known = "00000000000000000000000000000001"
	const unknown = "00000000000000000000000000000002"
	const pending = "00000000000000000000000000000003"
	for _, name := range []string{"record-" + known, "record-" + unknown, ".pending-" + pending} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("synthetic"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(root, "record-"+known), filepath.Join(root, "record-00000000000000000000000000000004")); err != nil {
		t.Fatal(err)
	}
	grant := browserProfileGrant{Tenant: "00000000-0000-4000-8000-000000008712", Profile: "00000000-0000-4000-8000-000000008713"}
	refs := []browserProfileRecordRef{{Grant: grant, Generation: 1, ID: known, Digest: [32]byte{1}}}
	got, err := inspectBrowserRecordFiles(root, refs, 8)
	if err != nil || len(got.Unreferenced) != 1 || got.Unreferenced[0] != unknown ||
		len(got.Pending) != 1 || got.Pending[0] != pending || len(got.Unexpected) != 1 {
		t.Fatal("incorrect inventory", err)
	}
	if _, err := inspectBrowserRecordFiles(root, refs, 3); err == nil {
		t.Fatal("directory budget exceeded")
	}
	names, err := os.ReadDir(root)
	if err != nil || len(names) != 4 {
		t.Fatal("inventory modified directory", err)
	}
}
