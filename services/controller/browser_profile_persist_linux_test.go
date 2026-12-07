package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestBrowserProfileRecordPersistence(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	key := bytes.Repeat([]byte{42}, 32)
	grant := browserProfileGrant{Tenant: "00000000-0000-4000-8000-000000008712", Profile: "00000000-0000-4000-8000-000000008713"}
	plain := []byte("synthetic persisted record")
	id, err := persistBrowserProfileRecord(root, key, grant, plain)
	if err != nil {
		t.Fatal(err)
	}
	second, err := persistBrowserProfileRecord(root, key, grant, plain)
	if err != nil || second == id {
		t.Fatal("unique record publication failed", err)
	}
	got, err := readPersistedBrowserProfileRecord(root, id, key, grant)
	if err != nil || !bytes.Equal(got, plain) {
		t.Fatal("persisted record failed", err)
	}
	path := filepath.Join(root, "record-"+id)
	raw, err := os.ReadFile(path)
	if err != nil || bytes.Contains(raw, plain) {
		t.Fatal("plaintext persisted", err)
	}
	reject := func(id string, g browserProfileGrant) {
		t.Helper()
		if out, err := readPersistedBrowserProfileRecord(root, id, key, g); err == nil || out != nil {
			t.Fatal("unsafe record accepted")
		}
	}
	reject("../escape", grant)
	reject(id, browserProfileGrant{Tenant: grant.Profile, Profile: grant.Tenant})
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	reject(id, grant)
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	raw[len(raw)-1] ^= 1
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	reject(id, grant)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "record-"+second), path); err != nil {
		t.Fatal(err)
	}
	reject(id, grant)
	got, err = readPersistedBrowserProfileRecord(root, second, key, grant)
	if err != nil || !bytes.Equal(got, plain) {
		t.Fatal("independent record damaged", err)
	}
}
