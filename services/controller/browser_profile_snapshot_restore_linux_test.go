package main

import (
	"archive/tar"
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestBrowserSnapshotRestoreRejectsMissingRuntime(t *testing.T) {
	if restoreBrowserSnapshot(context.Background(), nil, nil, nil) == nil {
		t.Fatal("missing runtime admitted")
	}
}

func TestBrowserSnapshotRestoreFiles(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("requires privileged fixture for mapped UID ownership")
	}
	_, target, _, _, _ := browserViewFixture(t)
	id := browserRuntimeIdentity{UID: 46007, GID: 46007}
	identities, err := newBrowserRuntimeMap([]browserRuntimeBinding{{Grant: target.Grant, Identity: id}})
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if os.Chmod(root, 0700) != nil || os.Chown(root, int(id.UID), int(id.GID)) != nil {
		t.Fatal("fixture ownership")
	}
	dir, err := os.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	runtime := &authorizedBrowserRuntime{hold: &browserProfileHold{}, dir: dir, grant: target.Grant}
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	if w.WriteHeader(&tar.Header{Name: "Default/", Typeflag: tar.TypeDir, Mode: 0700}) != nil ||
		w.WriteHeader(&tar.Header{Name: "Default/Preferences", Typeflag: tar.TypeReg, Mode: 0600, Size: 3}) != nil {
		t.Fatal("fixture archive")
	}
	if _, err := w.Write([]byte("abc")); err != nil || w.Close() != nil {
		t.Fatal("fixture write")
	}
	ctx := context.Background()
	if restoreBrowserSnapshot(ctx, runtime, identities, []byte("invalid")) == nil {
		t.Fatal("invalid snapshot accepted")
	}
	recordRoot := t.TempDir()
	if err := os.Chmod(recordRoot, 0700); err != nil {
		t.Fatal(err)
	}
	key := make([]byte, 32)
	head, err := stageBrowserProfileVersion(recordRoot, key, target.Grant, 0, b.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	stale := head
	stale.Generation++
	if restoreVerifiedBrowserHead(ctx, runtime, identities, recordRoot, key, head, func(context.Context) (browserProfileRecordRef, error) {
		return stale, nil
	}) == nil {
		t.Fatal("stale head admitted")
	}
	if _, err := os.Stat(filepath.Join(root, "chrome-profile")); !os.IsNotExist(err) {
		t.Fatal("stale authority mutated destination")
	}
	if err := restoreVerifiedBrowserHead(ctx, runtime, identities, recordRoot, key, head, func(context.Context) (browserProfileRecordRef, error) {
		return head, nil
	}); err != nil {
		t.Fatal("verified restore failed", err)
	}
	file := filepath.Join(root, "chrome-profile", "Default", "Preferences")
	got, err := os.ReadFile(file)
	if err != nil || string(got) != "abc" {
		t.Fatal("restored bytes mismatch", err)
	}
	info, err := os.Stat(file)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("restored permissions mismatch", err)
	}
	if restoreBrowserSnapshot(ctx, runtime, identities, b.Bytes()) == nil {
		t.Fatal("existing profile overwritten")
	}
}
