package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestBrowserRuntimeStopRetainsHoldOnFailure(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	grant := browserProfileGrant{Tenant: "00000000-0000-4000-8000-000000008780", Profile: "00000000-0000-4000-8000-000000008781"}
	hold, err := acquireBrowserProfile(root, grant.Tenant, grant.Profile)
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.Open(root)
	if err != nil {
		hold.close()
		t.Fatal(err)
	}
	runtime := &authorizedBrowserRuntime{hold: hold, dir: dir, grant: grant}
	defer func() {
		if runtime.hold != nil {
			runtime.close()
		}
	}()
	for _, confirm := range []func() error{nil, func() error { return errBrowserNode }} {
		if finishBrowserRuntimeStop(runtime, confirm) == nil || runtime.hold != hold || runtime.dir != dir {
			t.Fatal("failed confirmation released runtime")
		}
		if duplicate, err := acquireBrowserProfile(root, grant.Tenant, grant.Profile); err == nil {
			duplicate.close()
			t.Fatal("exclusive lock was released")
		}
	}
	if err := finishBrowserRuntimeStop(runtime, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if runtime.hold != nil || runtime.dir != nil {
		t.Fatal("confirmed stop did not release handles")
	}
	again, err := acquireBrowserProfile(root, grant.Tenant, grant.Profile)
	if err != nil {
		t.Fatal("lock was not released", err)
	}
	defer again.close()
}

func TestBrowserRuntimeScopeRejectsNonCgroup(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	grant := browserProfileGrant{Tenant: "00000000-0000-4000-8000-000000008782", Profile: "00000000-0000-4000-8000-000000008783"}
	hold, err := acquireBrowserProfile(root, grant.Tenant, grant.Profile)
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.Open(root)
	if err != nil {
		hold.close()
		t.Fatal(err)
	}
	runtime := &authorizedBrowserRuntime{hold: hold, dir: dir, grant: grant}
	defer runtime.close()
	if err := os.WriteFile(filepath.Join(root, "cgroup.events"), []byte("populated 0\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "cgroup.kill"), []byte("sentinel"), 0600); err != nil {
		t.Fatal(err)
	}
	if scope, err := newBrowserRuntimeScope(dir, runtime); err == nil || scope != nil {
		t.Fatal("fake cgroup accepted")
	}
	if f, err := openBrowserScopeControl(dir, "cgroup.kill", os.O_WRONLY); err == nil {
		f.Close()
		t.Fatal("fake control accepted")
	}
	raw, err := os.ReadFile(filepath.Join(root, "cgroup.kill"))
	if err != nil || string(raw) != "sentinel" || runtime.hold != hold {
		t.Fatal("rejected scope changed control or runtime")
	}
}

func TestBrowserRuntimeStopSealsAdmissionOnCancellation(t *testing.T) {
	s := &browserRuntimeScope{monitor: func(context.Context) error { return nil }}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if s.stop(ctx) == nil || !s.started || s.monitor != nil || s.stopConfirmed {
		t.Fatal("cancelled stop left admission open or claimed confirmation")
	}
	if _, err := s.beginSupervision(context.Background()); err == nil {
		t.Fatal("unlaunched scope accepted a supervisor")
	}
}
