package main

import (
	"context"
	"sync"
	"testing"
)

func TestBrowserRuntimeRegistryBindingAndDrain(t *testing.T) {
	sessions, target, token, _, foreign := browserViewFixture(t)
	ctx := context.Background()
	allow := func(context.Context, principal, browserViewTarget, bool) error { return nil }
	var registry browserRuntimeRegistry
	entry, err := registry.register(target, sessions, allow)
	if err != nil {
		t.Fatal(err)
	}
	gate, err := registry.lookup(target)
	if err != nil || gate != entry.gate {
		t.Fatal("missing registered gate")
	}
	if _, err := gate.open(ctx, foreign); err == nil {
		t.Fatal("foreign tenant admitted")
	}
	view, err := gate.open(ctx, token)
	if err != nil {
		t.Fatal(err)
	}
	forged := target
	forged.Claim.Fence++
	if _, err := registry.lookup(forged); err == nil {
		t.Fatal("wrong fence accepted")
	}
	replacement := forged
	replacement.Claim.Reservation = "00000000-0000-4000-8000-000000008899"
	if _, err := registry.register(replacement, sessions, allow); err == nil {
		t.Fatal("duplicate profile accepted")
	}
	if registry.finishStopped(entry) == nil || registry.stop(entry) != nil {
		t.Fatal("invalid stop transition")
	}
	if _, err := registry.lookup(target); err == nil {
		t.Fatal("stopped gate returned")
	}
	select {
	case <-view.closed:
	default:
		t.Fatal("viewer not revoked")
	}
	if registry.finishStopped(entry) == nil {
		t.Fatal("released before drain")
	}
	if gate.finishDrained(view) != nil || registry.finishStopped(entry) != nil {
		t.Fatal("confirmed drain failed")
	}
	next, err := registry.register(replacement, sessions, allow)
	if err != nil {
		t.Fatal(err)
	}
	if registry.stop(entry) == nil || registry.finishStopped(entry) == nil {
		t.Fatal("stale handle accepted")
	}
	if registry.stop(next) != nil || registry.finishStopped(next) != nil {
		t.Fatal("replacement cleanup failed")
	}
}

func TestBrowserRuntimeRegistryConcurrentAdmission(t *testing.T) {
	sessions, target, _, _, _ := browserViewFixture(t)
	allow := func(context.Context, principal, browserViewTarget, bool) error { return nil }
	var registry browserRuntimeRegistry
	var wg sync.WaitGroup
	winners := make(chan *browserRuntimeEntry, 32)
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if entry, err := registry.register(target, sessions, allow); err == nil {
				winners <- entry
			}
		}()
	}
	wg.Wait()
	close(winners)
	if len(winners) != 1 {
		t.Fatalf("registration winners: %d", len(winners))
	}
	entry := <-winners
	if registry.stop(entry) != nil || registry.finishStopped(entry) != nil {
		t.Fatal("cleanup failed")
	}
}
