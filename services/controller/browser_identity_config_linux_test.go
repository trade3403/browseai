package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestBrowserRuntimeConfig(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "identities.json")
	grant := browserProfileGrant{Tenant: "00000000-0000-4000-8000-000000008740", Profile: "00000000-0000-4000-8000-000000008741"}
	id := browserRuntimeIdentity{UID: 43001, GID: 43001}
	for id.UID == uint32(os.Geteuid()) || id.GID == uint32(os.Getegid()) {
		id.UID++
		id.GID++
	}
	raw, err := json.Marshal([]browserRuntimeBinding{{Grant: grant, Identity: id}})
	if err != nil {
		t.Fatal(err)
	}
	write := func(data []byte) {
		t.Helper()
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	reject := func(p string) {
		t.Helper()
		if _, err := loadBrowserRuntimeMap(p); err == nil {
			t.Fatal("unsafe identity configuration accepted")
		}
	}
	reject(path)
	reject("relative.json")
	write(raw)
	m, err := loadBrowserRuntimeMap(path)
	if err != nil {
		t.Fatal(err)
	}
	got, err := m.resolve(grant)
	if err != nil || got != id {
		t.Fatal("binding mismatch", err)
	}
	for _, invalid := range [][]byte{nil, []byte("[]"), []byte("[{}]"), []byte("[{\"unknown\":1}]"), append(append([]byte{}, raw...), []byte("{}")...), make([]byte, 65537)} {
		write(invalid)
		reject(path)
	}
	write(raw)
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	reject(path)
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(root, "alias")
	if err := os.Symlink(path, alias); err != nil {
		t.Fatal(err)
	}
	reject(alias)
	hard := filepath.Join(root, "hard")
	if err := os.Link(path, hard); err != nil {
		t.Fatal(err)
	}
	reject(path)
	if err := os.Remove(hard); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(root, 0755); err != nil {
		t.Fatal(err)
	}
	reject(path)
}
