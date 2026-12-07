package main

import (
	"context"
	"testing"
)

func TestBrowserScopeRegistryRejectsUnlaunched(t *testing.T) {
	sessions, target, _, _, _ := browserViewFixture(t)
	allow := func(context.Context, principal, browserViewTarget, bool) error { return nil }
	var registry browserRuntimeRegistry
	scope := &browserRuntimeScope{launchTarget: target}
	if _, err := scope.registerLiveRuntime(&registry, sessions, allow); err == nil {
		t.Fatal("unlaunched scope registered")
	}
	if scope.finishRegisteredRuntime() == nil {
		t.Fatal("unconfirmed stop released")
	}
}

func TestBrowserScopeRegistryFailedStopRetainsEntry(t *testing.T) {
	sessions, target, _, _, _ := browserViewFixture(t)
	allow := func(context.Context, principal, browserViewTarget, bool) error { return nil }
	var registry browserRuntimeRegistry
	entry, err := registry.register(target, sessions, allow)
	if err != nil {
		t.Fatal(err)
	}
	scope := &browserRuntimeScope{registry: &registry, entry: entry}
	if scope.stop(context.Background()) == nil {
		t.Fatal("missing cgroup accepted")
	}
	if _, err := registry.lookup(target); err == nil {
		t.Fatal("failed stop left viewer gate open")
	}
	if scope.finishRegisteredRuntime() == nil {
		t.Fatal("failed stop released entry")
	}
	if _, err := registry.register(target, sessions, allow); err == nil {
		t.Fatal("failed stop allowed duplicate")
	}
}
