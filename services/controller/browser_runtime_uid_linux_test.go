package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

func TestBrowserRuntimeRealUIDIsolation(t *testing.T) {
	if os.Getenv("BROWSEAI_REQUIRE_UID_TEST") != "1" {
		t.Skip("requires dedicated privileged Linux CI fixture")
	}
	if os.Geteuid() != 0 {
		t.Fatal("privileged fixture required")
	}
	a := browserProfileGrant{Tenant: "00000000-0000-4000-8000-000000008760", Profile: "00000000-0000-4000-8000-000000008761"}
	b := browserProfileGrant{Tenant: "00000000-0000-4000-8000-000000008762", Profile: "00000000-0000-4000-8000-000000008763"}
	first := browserRuntimeIdentity{UID: 46001, GID: 46001}
	second := browserRuntimeIdentity{UID: 46002, GID: 46002}
	m, err := newBrowserRuntimeMap([]browserRuntimeBinding{{Grant: a, Identity: first}, {Grant: b, Identity: second}})
	if err != nil {
		t.Fatal(err)
	}
	root, err := os.MkdirTemp("/var/lib", "browseai-uid-test-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	if err := os.Chmod(root, 0711); err != nil {
		t.Fatal(err)
	}
	makeLeaf := func(g browserProfileGrant, id browserRuntimeIdentity) string {
		t.Helper()
		parent := filepath.Join(root, g.Tenant)
		leaf := filepath.Join(parent, g.Profile)
		if err := os.Mkdir(parent, 0711); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(leaf, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chown(leaf, int(id.UID), int(id.GID)); err != nil {
			t.Fatal(err)
		}
		f, err := openBrowserRuntimeDir(root, g, m)
		if err != nil {
			t.Fatal("valid runtime directory rejected", err)
		}
		f.Close()
		return leaf
	}
	leafA := makeLeaf(a, first)
	leafB := makeLeaf(b, second)
	control := filepath.Join(root, "control")
	if err := os.Mkdir(control, 0700); err != nil {
		t.Fatal(err)
	}
	hold, err := acquireBrowserProfile(control, a.Tenant, a.Profile)
	if err != nil {
		t.Fatal(err)
	}
	defer hold.close()
	credential := filepath.Join(control, "credential")
	if err := os.WriteFile(credential, []byte("synthetic fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	lock := filepath.Join(control, a.Tenant, a.Profile, ".browseai.lock")
	run := func(id browserRuntimeIdentity, own, other string) {
		t.Helper()
		cred, err := browserRuntimeCredential(id)
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("/bin/sh", "-eu", "-c", `test "$(id -u)" = "$1"; test "$(id -g)" = "$2"; test "$(id -G)" = "$2"; printf fixture > "$3/probe"; test "$(cat "$3/probe")" = fixture; test ! -r "$4"; test ! -w "$4"; test ! -x "$4"; test ! -r "$5"; test ! -w "$5"; test ! -r "$6"; test ! -w "$6"; if (printf denied > "$4/foreign") 2>/dev/null; then exit 91; fi; if (printf denied > "$5") 2>/dev/null; then exit 92; fi; if (printf denied > "$6") 2>/dev/null; then exit 93; fi`, "fixture", strconv.FormatUint(uint64(id.UID), 10), strconv.FormatUint(uint64(id.GID), 10), own, other, credential, lock)
		cmd.Dir = "/"
		cmd.Env = []string{"PATH=/usr/bin:/bin", "LC_ALL=C"}
		cmd.SysProcAttr = &syscall.SysProcAttr{Credential: cred}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("isolated process failed: %v %s", err, strings.TrimSpace(string(out)))
		}
		if _, err := os.Stat(filepath.Join(other, "foreign")); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("foreign write was not denied", err)
		}
	}
	run(first, leafA, leafB)
	run(second, leafB, leafA)
	raw, err := os.ReadFile(credential)
	if err != nil || string(raw) != "synthetic fixture" {
		t.Fatal("control credential changed", err)
	}
	// The same mandatory privileged fixture exercises the linked hold.
	if err := hold.close(); err != nil {
		t.Fatal(err)
	}
	token, err := newBrowserCredential()
	if err != nil {
		t.Fatal(err)
	}
	in := browserProfileRequest{ID: a.Tenant, Reservation: a.Profile, Generation: 1, Fence: 1}
	calls := 0
	denyAt := 0
	check := func(_ context.Context, got browserProfileRequest, credential string) (browserProfileGrant, error) {
		calls++
		if got != in || credential != token || calls == denyAt {
			return browserProfileGrant{}, errBrowserNode
		}
		return a, nil
	}
	ctx := context.Background()
	denyAt = 3
	if h, err := acquireAuthorizedBrowserRuntime(ctx, control, root, in, token, check, m); err == nil {
		h.close()
		t.Fatal("revoked runtime accepted")
	}
	denyAt = 0
	h, err := acquireAuthorizedBrowserRuntime(ctx, control, root, in, token, check, m)
	if err != nil {
		t.Fatal("valid linked runtime rejected", err)
	}
	if h.grant != a || h.dir == nil {
		t.Fatal("wrong runtime binding")
	}
	if duplicate, err := acquireAuthorizedBrowserRuntime(ctx, control, root, in, token, check, m); err == nil {
		duplicate.close()
		t.Fatal("duplicate runtime accepted")
	}
	if err := h.close(); err != nil {
		t.Fatal(err)
	}
	h, err = acquireAuthorizedBrowserRuntime(ctx, control, root, in, token, check, m)
	if err != nil {
		t.Fatal("runtime lock was not released", err)
	}
	if err := h.close(); err != nil {
		t.Fatal(err)
	}
}
