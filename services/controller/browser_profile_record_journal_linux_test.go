package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestBrowserRecordIntentDiscovery(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	key := bytes.Repeat([]byte{19}, 32)
	grant := browserProfileGrant{Tenant: "00000000-0000-4000-8000-000000008712", Profile: "00000000-0000-4000-8000-000000008713"}
	v := browserRecordIntent{Previous: browserProfileRecordRef{Grant: grant}, Candidate: browserProfileRecordRef{Grant: grant, Generation: 1, ID: "00000000000000000000000000000001", Digest: [32]byte{1}}}
	if err := saveBrowserRecordIntent(root, key, v); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".pending-intent-test"), []byte("incomplete"), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := discoverBrowserRecordIntents(root, key, 4)
	if err != nil || len(got) != 1 || got[0] != v {
		t.Fatal("intent discovery failed", err)
	}
	if _, err := discoverBrowserRecordIntents(root, key, 1); err == nil {
		t.Fatal("directory budget exceeded")
	}
	if _, err := discoverBrowserRecordIntents(root, bytes.Repeat([]byte{20}, 32), 4); err == nil {
		t.Fatal("wrong key accepted")
	}
	if err := os.WriteFile(filepath.Join(root, "intent-invalid"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := discoverBrowserRecordIntents(root, key, 4); err == nil {
		t.Fatal("malformed intent ignored")
	}
}
