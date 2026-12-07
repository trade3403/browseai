package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBrowserRuntimeDirectoryRejectsUnsafe(t *testing.T) {
	grant := browserProfileGrant{Tenant: "00000000-0000-4000-8000-000000008750", Profile: "00000000-0000-4000-8000-000000008751"}
	id := browserRuntimeIdentity{UID: 44001, GID: 44001}
	for id.UID == uint32(os.Geteuid()) || id.GID == uint32(os.Getegid()) {
		id.UID++
		id.GID++
	}
	m, err := newBrowserRuntimeMap([]browserRuntimeBinding{{Grant: grant, Identity: id}})
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	reject := func(path string, g browserProfileGrant, mapping *browserRuntimeMap) {
		t.Helper()
		if f, err := openBrowserRuntimeDir(path, g, mapping); err == nil {
			f.Close()
			t.Fatal("unsafe runtime directory accepted")
		}
	}
	reject(root, grant, nil)
	reject(root, browserProfileGrant{}, m)
	reject("relative", grant, m)
	reject("/", grant, m)
	if err := os.MkdirAll(filepath.Join(root, grant.Tenant, grant.Profile), 0700); err != nil {
		t.Fatal(err)
	}
	reject(root, grant, m)
}
