package main

import (
	"os"
	"os/exec"
	"testing"
)

func TestBrowserProfileCrossProcess(t *testing.T) {
	const tenant = "00000000-0000-4000-8000-000000008610"
	const profile = "00000000-0000-4000-8000-000000008611"
	if root := os.Getenv("BROWSEAI_TEST_PROFILE_CHILD_ROOT"); root != "" {
		h, err := acquireBrowserProfile(root, tenant, profile)
		if os.Getenv("BROWSEAI_TEST_PROFILE_CHILD_EXPECT") == "blocked" {
			if err == nil {
				h.close()
				t.Fatal("cross-process lock not exclusive")
			}
			return
		}
		if err != nil {
			t.Fatal("cross-process lock not reusable", err)
		}
		if err := h.close(); err != nil {
			t.Fatal(err)
		}
		return
	}
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	h, err := acquireBrowserProfile(root, tenant, profile)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if h.lock != nil {
			h.close()
		}
	}()
	run := func(expect string) {
		t.Helper()
		cmd := exec.Command(os.Args[0], "-test.run=^TestBrowserProfileCrossProcess$")
		cmd.Env = append(os.Environ(), "BROWSEAI_TEST_PROFILE_CHILD_ROOT="+root, "BROWSEAI_TEST_PROFILE_CHILD_EXPECT="+expect)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatal("profile child failed", err, string(out))
		}
	}
	run("blocked")
	if err := h.close(); err != nil {
		t.Fatal(err)
	}
	run("available")
}
