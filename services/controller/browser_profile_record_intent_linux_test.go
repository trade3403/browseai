package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestBrowserRecordIntentPersistence(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	key := bytes.Repeat([]byte{17}, 32)
	grant := browserProfileGrant{Tenant: "00000000-0000-4000-8000-000000008712", Profile: "00000000-0000-4000-8000-000000008713"}
	v := browserRecordIntent{Previous: browserProfileRecordRef{Grant: grant}, Candidate: browserProfileRecordRef{Grant: grant, Generation: 1, ID: "00000000000000000000000000000001", Digest: [32]byte{1}}}
	if err := saveBrowserRecordIntent(root, key, v); err != nil {
		t.Fatal(err)
	}
	got, err := loadBrowserRecordIntent(root, v.Candidate.ID, key)
	if err != nil || got != v {
		t.Fatal("durable intent not recovered", err)
	}
	if saveBrowserRecordIntent(root, key, v) == nil {
		t.Fatal("intent overwritten")
	}
	if _, err := loadBrowserRecordIntent(root, v.Candidate.ID, bytes.Repeat([]byte{18}, 32)); err == nil {
		t.Fatal("wrong journal key accepted")
	}
	if _, err := loadBrowserRecordIntent(root, "../escape", key); err == nil {
		t.Fatal("invalid ID accepted")
	}
	path := filepath.Join(root, "intent-"+v.Candidate.ID)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	data[len(data)-1] ^= 1
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadBrowserRecordIntent(root, v.Candidate.ID, key); err == nil {
		t.Fatal("tampered journal accepted")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "missing"), path); err != nil {
		t.Fatal(err)
	}
	if _, err := loadBrowserRecordIntent(root, v.Candidate.ID, key); err == nil {
		t.Fatal("symlink accepted")
	}
}
