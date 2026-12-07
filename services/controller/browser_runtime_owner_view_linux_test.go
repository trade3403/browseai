package main

import (
	"context"
	"net"
	"testing"
)

func TestBrowserScopeOwnerViewRejectsMissingDependencies(t *testing.T) {
	var scope browserRuntimeScope
	var registry browserRuntimeRegistry
	backend := func(context.Context, browserViewTarget) (net.Conn, error) {
		t.Fatal("invalid admission opened backend")
		return nil, errBrowserNode
	}
	if handler, err := scope.registerOwnerView(context.Background(), "https://example.test", &registry, nil, backend); err == nil || handler != nil {
		t.Fatal("missing auth database accepted")
	}
	if len(registry.entries) != 0 {
		t.Fatal("invalid admission created registry entry")
	}
}
