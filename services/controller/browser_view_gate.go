package main

import (
	"context"
	"sync"
	"time"
)

const browserViewLimit = 8

// One gate belongs to one verified live runtime. A trusted runtime registry
// must retain it until all transports are drained; never construct it from
// an HTTP request. Both claim and profile are immutable for its lifetime.
type browserViewTarget struct {
	Claim browserProfileRequest
	Grant browserProfileGrant
}

// The trusted control plane must check the current reservation and user
// permission. Control additionally requires explicit human approval.
// A client's requested mode is not an authorization decision.
type browserViewAuthorizer func(context.Context, principal, browserViewTarget, bool) error

type browserViewConnection struct {
	digest sessionDigest
	user   principal
	closed chan struct{}
	dead   bool
}

type browserViewGate struct {
	mu         sync.Mutex
	target     browserViewTarget
	sessions   sessionStore
	authorize  browserViewAuthorizer
	stopped    bool
	views      map[*browserViewConnection]struct{}
	controller *browserViewConnection
}

func newBrowserViewGate(target browserViewTarget, sessions sessionStore, authorize browserViewAuthorizer) (*browserViewGate, error) {
	if sessions == nil || authorize == nil || !validBrowserProfileRequest(target.Claim) || !validBrowserProfileGrant(target.Grant) {
		return nil, errBrowserNode
	}
	return &browserViewGate{target: target, sessions: sessions, authorize: authorize, views: make(map[*browserViewConnection]struct{})}, nil
}

// Only the digest is retained. Resolve the session and live target again on
// each authorization, including input admission. This is a policy primitive,
// not an HTTP handler or a transport; callers must honor cancellation and
// serialize input forwarding with transport shutdown.
func (g *browserViewGate) check(ctx context.Context, digest sessionDigest, control bool) (principal, error) {
	if g == nil || ctx == nil || ctx.Err() != nil {
		return principal{}, errBrowserNode
	}
	probe, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	p, err := g.sessions.resolve(probe, digest)
	if err != nil || probe.Err() != nil || !validSessionPrincipal(p) ||
		!resourceUUID.MatchString(p.userID) || p.tenantID != g.target.Grant.Tenant {
		return principal{}, errBrowserNode
	}
	if g.authorize(probe, p, g.target, control) != nil || probe.Err() != nil {
		return principal{}, errBrowserNode
	}
	return p, nil
}

// All newly admitted viewers are read-only, even administrators.
func (g *browserViewGate) open(ctx context.Context, token string) (*browserViewConnection, error) {
	digest, err := digestSession(token)
	if err != nil {
		return nil, errBrowserNode
	}
	p, err := g.check(ctx, digest, false)
	if err != nil {
		return nil, errBrowserNode
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.stopped || ctx.Err() != nil || len(g.views) >= browserViewLimit {
		return nil, errBrowserNode
	}
	v := &browserViewConnection{digest: digest, user: p, closed: make(chan struct{})}
	g.views[v] = struct{}{}
	return v, nil
}

func (g *browserViewGate) liveLocked(v *browserViewConnection) bool {
	_, found := g.views[v]
	return !g.stopped && found && v != nil && !v.dead
}

func (g *browserViewGate) revokeLocked(v *browserViewConnection) {
	if _, found := g.views[v]; found && !v.dead {
		v.dead = true
		close(v.closed)
	}
}

// The current viewer is checked again before claiming exclusive manual
// control. Revoked owners still occupy the slot until their transport has
// actually drained; expiration alone is not a safe handoff.
func (g *browserViewGate) acquireControl(ctx context.Context, v *browserViewConnection) error {
	if g == nil || v == nil || ctx == nil {
		return errBrowserNode
	}
	g.mu.Lock()
	live := g.liveLocked(v) && g.controller == nil
	g.mu.Unlock()
	if !live {
		return errBrowserNode
	}
	p, err := g.check(ctx, v.digest, true)
	g.mu.Lock()
	defer g.mu.Unlock()
	if err != nil || p != v.user || ctx.Err() != nil {
		g.revokeLocked(v)
		return errBrowserNode
	}
	if !g.liveLocked(v) || g.controller != nil {
		return errBrowserNode
	}
	g.controller = v
	return nil
}

// The transport must call this before viewing or accepting input. No input
// or screen content is retained here. A view-only connection never obtains
// input permission merely by requesting it.
func (g *browserViewGate) validate(ctx context.Context, v *browserViewConnection, input bool) error {
	if g == nil || v == nil || ctx == nil {
		return errBrowserNode
	}
	g.mu.Lock()
	live := g.liveLocked(v) && (!input || g.controller == v)
	g.mu.Unlock()
	if !live {
		return errBrowserNode
	}
	p, err := g.check(ctx, v.digest, input)
	g.mu.Lock()
	defer g.mu.Unlock()
	if err != nil || p != v.user || ctx.Err() != nil {
		g.revokeLocked(v)
		return errBrowserNode
	}
	if !g.liveLocked(v) || (input && g.controller != v) {
		return errBrowserNode
	}
	return nil
}

// Signal transport shutdown without freeing its exclusive control slot.
func (g *browserViewGate) revoke(v *browserViewConnection) {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.revokeLocked(v)
}

// Only the trusted transport owner may call this after all forwarding
// goroutines have stopped. It is not a client-supplied acknowledgement.
func (g *browserViewGate) finishDrained(v *browserViewConnection) error {
	if g == nil {
		return errBrowserNode
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, found := g.views[v]; !found || !v.dead {
		return errBrowserNode
	}
	delete(g.views, v)
	if g.controller == v {
		g.controller = nil
	}
	return nil
}

// Runtime loss seals this gate permanently. Existing viewers receive a
// shutdown signal; new reservations require a different trusted gate.
func (g *browserViewGate) stop() {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.stopped = true
	for v := range g.views {
		g.revokeLocked(v)
	}
}
