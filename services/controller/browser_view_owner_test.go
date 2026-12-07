package main

import (
	"context"
	"testing"
)

func TestBrowserOwnerAuthorizer(t *testing.T) {
	sessions, target, owner, other, foreign := browserViewFixture(t)
	ctx := context.Background()
	p, err := (sessionService{store: sessions}).authenticate(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	active := true
	check := browserOwnerAuthorizer(func(_ context.Context, got principal, binding browserViewTarget) (bool, error) {
		return active && got == p && binding == target, nil
	})
	gate, err := newBrowserViewGate(target, sessions, check)
	if err != nil {
		t.Fatal(err)
	}
	for _, token := range []string{other, foreign} {
		if _, err := gate.open(ctx, token); err == nil {
			t.Fatal("nonowner admitted")
		}
	}
	view, err := gate.open(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	active = false
	if gate.validate(ctx, view, false) == nil {
		t.Fatal("expired claim accepted")
	}
	if gate.finishDrained(view) != nil {
		t.Fatal("revoked viewer not drained")
	}
	active = true
	if check(ctx, p, target, true) == nil {
		t.Fatal("read policy granted manual control")
	}
	wrong := target
	wrong.Claim.Fence++
	if check(ctx, p, wrong, false) == nil {
		t.Fatal("wrong fence accepted")
	}
	if newBrowserOwnerAuthorizer(nil)(ctx, p, target, false) == nil {
		t.Fatal("missing database accepted")
	}
}
