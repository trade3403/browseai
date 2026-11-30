package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestBrowserProfileKeyProvisionAndRotate(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	first := filepath.Join(root, "key-1")
	second := filepath.Join(root, "key-2")
	for _, path := range []string{first, second} {
		if err := provisionBrowserProfileKey(path); err != nil {
			t.Fatal(err)
		}
	}
	oldKey, err := loadBrowserProfileKey(first)
	if err != nil {
		t.Fatal(err)
	}
	defer clear(oldKey)
	newKey, err := loadBrowserProfileKey(second)
	if err != nil {
		t.Fatal(err)
	}
	defer clear(newKey)
	if bytes.Equal(oldKey, newKey) {
		t.Fatal("duplicate generated key")
	}
	if provisionBrowserProfileKey(first) == nil || provisionBrowserProfileKey("relative") == nil {
		t.Fatal("unsafe key provisioning accepted")
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(first, link); err != nil {
		t.Fatal(err)
	}
	if provisionBrowserProfileKey(link) == nil {
		t.Fatal("symlink destination accepted")
	}
	preserved, err := loadBrowserProfileKey(first)
	if err != nil || !bytes.Equal(preserved, oldKey) {
		t.Fatal("old key changed")
	}
	clear(preserved)
	grant := browserProfileGrant{Tenant: "00000000-0000-4000-8000-000000008712", Profile: "00000000-0000-4000-8000-000000008713"}
	plain := []byte("synthetic rotation fixture")
	record, err := sealBrowserProfileRecord(oldKey, grant, plain)
	if err != nil {
		t.Fatal(err)
	}
	rotated, err := rotateBrowserProfileRecord(oldKey, newKey, grant, record)
	if err != nil {
		t.Fatal(err)
	}
	got, err := openBrowserProfileRecord(newKey, grant, rotated)
	if err != nil || !bytes.Equal(got, plain) {
		t.Fatal("rotated record rejected")
	}
	if _, err := openBrowserProfileRecord(oldKey, grant, rotated); err == nil {
		t.Fatal("old key accepted rotated record")
	}
	if _, err := rotateBrowserProfileRecord(oldKey, oldKey, grant, record); err == nil {
		t.Fatal("same key accepted")
	}
	if _, err := rotateBrowserProfileRecord(newKey, oldKey, grant, record); err == nil {
		t.Fatal("wrong old key accepted")
	}
	record[len(record)-1] ^= 1
	if _, err := rotateBrowserProfileRecord(oldKey, newKey, grant, record); err == nil {
		t.Fatal("tampered record accepted")
	}
}
