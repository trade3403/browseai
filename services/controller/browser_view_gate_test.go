package main

import (
	"context"
	"sync"
	"testing"
)

type browserViewFixtureSessions struct {
	mu    sync.Mutex
	users map[sessionDigest]principal
}

func (s *browserViewFixtureSessions) issue(_ context.Context, p principal, d sessionDigest) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.users[d] = p
	return true, nil
}

func (s *browserViewFixtureSessions) resolve(_ context.Context, d sessionDigest) (principal, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.users[d]
	if !ok {
		return principal{}, errUnauthenticated
	}
	return p, nil
}

func (s *browserViewFixtureSessions) revoke(_ context.Context, d sessionDigest) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.users, d)
	return nil
}

func browserViewFixture(t *testing.T) (*browserViewFixtureSessions, browserViewTarget, string, string, string) {
	t.Helper()
	sessions := &browserViewFixtureSessions{users: make(map[sessionDigest]principal)}
	target := browserViewTarget{
		Claim: browserProfileRequest{ID: "00000000-0000-4000-8000-000000008800", Generation: 1, Reservation: "00000000-0000-4000-8000-000000008801", Fence: 2},
		Grant: browserProfileGrant{Tenant: "00000000-0000-4000-8000-000000008802", Profile: "00000000-0000-4000-8000-000000008803"},
	}
	issue := func(p principal) string {
		token, err := (sessionService{store: sessions}).issueVerified(context.Background(), p)
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	one := issue(principal{tenantID: target.Grant.Tenant, userID: "00000000-0000-4000-8000-000000008804", role: roleUser})
	two := issue(principal{tenantID: target.Grant.Tenant, userID: "00000000-0000-4000-8000-000000008805", role: roleUser})
	other := issue(principal{tenantID: "00000000-0000-4000-8000-000000008806", userID: "00000000-0000-4000-8000-000000008807", role: rolePlatformAdmin})
	return sessions, target, one, two, other
}

func TestBrowserViewGateExclusiveControl(t *testing.T) {
	ctx := context.Background()
	sessions, target, one, two, other := browserViewFixture(t)
	approval := false
	authorize := func(_ context.Context, _ principal, got browserViewTarget, control bool) error {
		if got != target || control && !approval {
			return errBrowserNode
		}
		return nil
	}
	g, err := newBrowserViewGate(target, sessions, authorize)
	if err != nil {
		t.Fatal(err)
	}
	for _, token := range []string{"", other} {
		if v, err := g.open(ctx, token); err == nil || v != nil {
			t.Fatal("unauthenticated or cross-tenant viewer accepted")
		}
	}
	a, err := g.open(ctx, one)
	if err != nil {
		t.Fatal(err)
	}
	if g.validate(ctx, a, false) != nil || g.validate(ctx, a, true) == nil {
		t.Fatal("read-only policy failed")
	}
	if g.acquireControl(ctx, a) == nil {
		t.Fatal("control without approval")
	}
	select {
	case <-a.closed:
	default:
		t.Fatal("denied control did not revoke connection")
	}
	if g.finishDrained(a) != nil {
		t.Fatal("revoked connection did not drain")
	}
	a, err = g.open(ctx, one)
	if err != nil {
		t.Fatal(err)
	}
	b, err := g.open(ctx, two)
	if err != nil {
		t.Fatal(err)
	}
	approval = true
	if g.acquireControl(ctx, a) != nil || g.validate(ctx, a, true) != nil || g.acquireControl(ctx, b) == nil ||
		g.validate(ctx, b, true) == nil || g.validate(ctx, b, false) != nil {
		t.Fatal("exclusive control invariant failed")
	}
	if g.finishDrained(a) == nil {
		t.Fatal("active control released without revocation")
	}
	if err := (sessionService{store: sessions}).logout(ctx, one); err != nil {
		t.Fatal(err)
	}
	if g.validate(ctx, a, true) == nil || g.acquireControl(ctx, b) == nil {
		t.Fatal("logout did not fence or prematurely released control")
	}
	select {
	case <-a.closed:
	default:
		t.Fatal("logout did not signal transport")
	}
	if g.finishDrained(a) != nil || g.acquireControl(ctx, b) != nil || g.validate(ctx, b, true) != nil {
		t.Fatal("confirmed drain did not allow handoff")
	}
	if g.validate(ctx, a, false) == nil || g.finishDrained(a) == nil {
		t.Fatal("stale handle reused")
	}
	g.stop()
	g.stop()
	if g.validate(ctx, b, false) == nil || g.validate(ctx, b, true) == nil || g.acquireControl(ctx, b) == nil {
		t.Fatal("stopped runtime still accessible")
	}
	select {
	case <-b.closed:
	default:
		t.Fatal("stop did not signal viewer")
	}
	if g.finishDrained(b) != nil {
		t.Fatal("stopped viewer did not drain")
	}
	if _, err := g.open(ctx, two); err == nil {
		t.Fatal("stopped gate reopened")
	}
}

func TestBrowserViewGateConcurrentAdmission(t *testing.T) {
	ctx := context.Background()
	sessions, target, one, _, _ := browserViewFixture(t)
	g, err := newBrowserViewGate(target, sessions, func(context.Context, principal, browserViewTarget, bool) error {
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	accepted := make(chan *browserViewConnection, 32)
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if v, err := g.open(ctx, one); err == nil {
				accepted <- v
			}
		}()
	}
	wg.Wait()
	close(accepted)
	if len(accepted) != browserViewLimit {
		t.Fatalf("viewer capacity: %d", len(accepted))
	}
	winners := make(chan *browserViewConnection, browserViewLimit)
	for v := range accepted {
		wg.Add(1)
		go func(v *browserViewConnection) {
			defer wg.Done()
			if g.acquireControl(ctx, v) == nil {
				winners <- v
			}
		}(v)
	}
	wg.Wait()
	close(winners)
	if len(winners) != 1 {
		t.Fatalf("control winners: %d", len(winners))
	}
	winner := <-winners
	g.revoke(winner)
	g.revoke(winner)
	if g.validate(ctx, winner, true) == nil {
		t.Fatal("revoked winner retained input")
	}
	if g.finishDrained(winner) != nil {
		t.Fatal("drain failed")
	}
	if _, err := g.open(ctx, one); err != nil {
		t.Fatal("capacity not returned")
	}
	g.stop()
}

func TestBrowserViewGateInvalidation(t *testing.T) {
	ctx := context.Background()
	sessions, target, one, _, _ := browserViewFixture(t)
	allow := func(context.Context, principal, browserViewTarget, bool) error { return nil }
	if _, err := newBrowserViewGate(browserViewTarget{}, sessions, allow); err == nil {
		t.Fatal("invalid target accepted")
	}
	if _, err := newBrowserViewGate(target, nil, allow); err == nil {
		t.Fatal("missing sessions accepted")
	}
	if _, err := newBrowserViewGate(target, sessions, nil); err == nil {
		t.Fatal("missing authorization accepted")
	}
	g, err := newBrowserViewGate(target, sessions, allow)
	if err != nil {
		t.Fatal(err)
	}
	v, err := g.open(ctx, one)
	if err != nil {
		t.Fatal(err)
	}
	otherGate, err := newBrowserViewGate(target, sessions, allow)
	if err != nil {
		t.Fatal(err)
	}
	if otherGate.validate(ctx, v, false) == nil || otherGate.acquireControl(ctx, v) == nil || otherGate.finishDrained(v) == nil {
		t.Fatal("foreign handle accepted")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if g.validate(cancelled, v, false) == nil {
		t.Fatal("cancelled view accepted")
	}
	if g.finishDrained(v) != nil {
		t.Fatal("cancelled view not fenced")
	}
	g.stop()
}
