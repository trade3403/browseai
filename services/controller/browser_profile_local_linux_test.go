package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBrowserProfileLocalHold(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	const tenant = "00000000-0000-4000-8000-000000008600"
	const other = "00000000-0000-4000-8000-000000008601"
	const profile = "00000000-0000-4000-8000-000000008602"
	h, err := acquireBrowserProfile(root, tenant, profile)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if h.lock != nil {
			h.close()
		}
	}()
	reject := func(root, tenant, profile string) {
		t.Helper()
		if hold, err := acquireBrowserProfile(root, tenant, profile); err == nil {
			hold.close()
			t.Fatal("unsafe or duplicate hold admitted")
		}
	}
	reject(root, tenant, profile)
	reject(root, "../escape", profile)
	reject("relative", tenant, profile)
	second, err := acquireBrowserProfile(root, other, profile)
	if err != nil {
		t.Fatal("independent tenant blocked", err)
	}
	if err := second.close(); err != nil {
		t.Fatal(err)
	}
	if err := h.close(); err != nil {
		t.Fatal(err)
	}
	again, err := acquireBrowserProfile(root, tenant, profile)
	if err != nil {
		t.Fatal("closed hold not reusable", err)
	}
	if err := again.close(); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, tenant, profile)
	info, err := os.Stat(dir)
	if err != nil || info.Mode().Perm() != 0700 {
		t.Fatal("profile directory not private", err)
	}
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	reject(root, tenant, profile)
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	lock := filepath.Join(dir, ".browseai.lock")
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(root, "target")
	if err := os.WriteFile(target, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, lock); err != nil {
		t.Fatal(err)
	}
	reject(root, tenant, profile)
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(target, lock); err != nil {
		t.Fatal(err)
	}
	reject(root, tenant, profile)
	alias := filepath.Join(root, "alias")
	if err := os.Symlink(root, alias); err != nil {
		t.Fatal(err)
	}
	reject(alias, tenant, profile)
}
