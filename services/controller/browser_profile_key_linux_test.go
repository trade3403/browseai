package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestBrowserProfileKeyFile(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "key")
	want := bytes.Repeat([]byte{42}, 32)
	if err := os.WriteFile(path, want, 0600); err != nil {
		t.Fatal(err)
	}
	got, err := loadBrowserProfileKey(path)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatal("valid protected key rejected", err)
	}
	clear(got)
	reject := func(path string) {
		t.Helper()
		if key, err := loadBrowserProfileKey(path); err == nil || key != nil {
			t.Fatal("unsafe key accepted")
		}
	}
	reject("relative")
	reject(filepath.Join(root, "missing"))
	reject(root)
	link := filepath.Join(root, "link")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	reject(link)
	hard := filepath.Join(root, "hard")
	if err := os.Link(path, hard); err != nil {
		t.Fatal(err)
	}
	reject(path)
	if err := os.Remove(hard); err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(root, "fifo")
	if err := unix.Mkfifo(fifo, 0600); err != nil {
		t.Fatal(err)
	}
	reject(fifo)
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	reject(path)
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(root, 0755); err != nil {
		t.Fatal(err)
	}
	reject(path)
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, want[:31], 0600); err != nil {
		t.Fatal(err)
	}
	reject(path)
	if err := os.WriteFile(path, append(want, 0), 0600); err != nil {
		t.Fatal(err)
	}
	reject(path)
}
