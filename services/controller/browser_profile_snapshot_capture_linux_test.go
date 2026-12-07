package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestBrowserSnapshotCaptureOffline(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("requires mapped UID fixture")
	}
	_, target, _, _, _ := browserViewFixture(t)
	id := browserRuntimeIdentity{UID: 46007, GID: 46007}
	identities, err := newBrowserRuntimeMap([]browserRuntimeBinding{{Grant: target.Grant, Identity: id}})
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	profile := filepath.Join(root, "chrome-profile")
	if err := os.Mkdir(profile, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(profile, "Preferences")
	if err := os.WriteFile(file, []byte("synthetic preferences"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{root, profile, file} {
		if err := os.Chown(p, int(id.UID), int(id.GID)); err != nil {
			t.Fatal(err)
		}
	}
	dir, err := os.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	runtime := &authorizedBrowserRuntime{hold: &browserProfileHold{}, dir: dir, grant: target.Grant}
	raw, err := captureBrowserSnapshot(context.Background(), runtime, identities)
	if err != nil {
		t.Fatal(err)
	}
	defer clear(raw)
	items, err := decodeBrowserSnapshot(raw)
	if err != nil || len(items) != 1 || string(items[0].data) != "synthetic preferences" {
		t.Fatal("snapshot round trip failed", err)
	}
	clearBrowserSnapshot(items)
	if err := os.Symlink(file, filepath.Join(profile, "link")); err != nil {
		t.Fatal(err)
	}
	if raw, err := captureBrowserSnapshot(context.Background(), runtime, identities); err == nil || raw != nil {
		t.Fatal("symlink admitted")
	}
}
