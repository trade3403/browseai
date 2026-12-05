package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBrowserCgroupPopulated(t *testing.T) {
	for _, tc := range []struct {
		raw       string
		populated bool
		valid     bool
	}{
		{"populated 0\nfrozen 0\n", false, true},
		{"frozen 1\npopulated 1\n", true, true},
		{"populated 0\nfuture 2\n", false, true},
		{"", false, false},
		{"frozen 0\n", false, false},
		{"populated 0", false, false},
		{"populated 0\npopulated 1\n", false, false},
		{"populated 2\n", false, false},
		{"populated 0 extra\n", false, false},
		{"populated 0\nfrozen -1\n", false, false},
		{"populated 0\n" + strings.Repeat("x", 4096), false, false},
	} {
		got, err := parseBrowserCgroupPopulated(tc.raw)
		if (err == nil) != tc.valid || (tc.valid && got != tc.populated) {
			t.Errorf("unexpected cgroup parse: valid=%v populated=%v", tc.valid, tc.populated)
		}
	}
}

func TestBrowserCgroupRejectsOrdinaryDirectory(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "cgroup.events"), []byte("populated 0\n"), 0600); err != nil {
		t.Fatal(err)
	}
	dir, err := os.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	if _, err := readBrowserCgroupPopulated(dir); err == nil {
		t.Fatal("ordinary file accepted as kernel state")
	}
	if waitBrowserCgroupEmpty(context.Background(), dir) == nil {
		t.Fatal("ordinary directory confirmed empty")
	}
}

func TestBrowserCgroupWait(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	calls := 0
	if err := waitBrowserCgroupEmptyWithProbe(ctx, func() (bool, error) {
		calls++
		return calls == 1, nil
	}); err != nil || calls != 2 {
		t.Fatal("did not wait for empty descendant state", calls, err)
	}
	calls = 0
	if err := waitBrowserCgroupEmptyWithProbe(ctx, func() (bool, error) {
		calls++
		return false, errBrowserNode
	}); err == nil || calls != 1 {
		t.Fatal("read failure treated as stopped")
	}
	stopped, stop := context.WithCancel(context.Background())
	if err := waitBrowserCgroupEmptyWithProbe(stopped, func() (bool, error) {
		stop()
		return false, nil
	}); err == nil {
		t.Fatal("cancelled observation treated as stopped")
	}
	calls = 0
	if err := waitBrowserCgroupEmptyWithProbe(stopped, func() (bool, error) {
		calls++
		return false, nil
	}); err == nil || calls != 0 {
		t.Fatal("cancelled context contacted probe")
	}
}
