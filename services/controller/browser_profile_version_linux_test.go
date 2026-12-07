package main

import (
	"bytes"
	"math"
	"os"
	"path/filepath"
	"testing"
)

func TestBrowserProfileVersionBinding(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	key := bytes.Repeat([]byte{42}, 32)
	grant := browserProfileGrant{Tenant: "00000000-0000-4000-8000-000000008712", Profile: "00000000-0000-4000-8000-000000008713"}
	first, err := stageBrowserProfileVersion(root, key, grant, 0, []byte("first"))
	if err != nil {
		t.Fatal(err)
	}
	second, err := stageBrowserProfileVersion(root, key, grant, first.Generation, []byte("second"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := openBrowserProfileVersion(root, key, grant, 2, second)
	if err != nil || string(got) != "second" {
		t.Fatal("current record rejected", err)
	}
	reject := func(ref browserProfileRecordRef) {
		t.Helper()
		if out, err := openBrowserProfileVersion(root, key, grant, 2, ref); err == nil || out != nil {
			t.Fatal("invalid record reference accepted")
		}
	}
	reject(first)
	changed := second
	changed.Grant = browserProfileGrant{Tenant: grant.Profile, Profile: grant.Tenant}
	reject(changed)
	changed = second
	changed.Digest = [32]byte{}
	reject(changed)
	changed = second
	changed.ID = first.ID
	reject(changed)
	old, err := os.ReadFile(filepath.Join(root, "record-"+first.ID))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "record-"+second.ID), old, 0600); err != nil {
		t.Fatal(err)
	}
	reject(second)
	if _, err := stageBrowserProfileVersion(root, key, grant, math.MaxUint64, nil); err == nil {
		t.Fatal("generation overflow accepted")
	}
}
