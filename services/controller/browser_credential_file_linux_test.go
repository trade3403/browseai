package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBrowserCredentialDirectory(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "credential")
	f, err := openBrowserCredentialFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(dir, "alias")
	if err := os.Symlink(dir, alias); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{path, link, filepath.Join(alias, "new"), "relative", dir + "/../new"} {
		if f, err := openBrowserCredentialFile(bad); err == nil {
			f.Close()
			t.Fatal("unsafe destination accepted")
		}
	}
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if f, err := openBrowserCredentialFile(filepath.Join(dir, "public")); err == nil {
		f.Close()
		t.Fatal("public directory accepted")
	}
}
