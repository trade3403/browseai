package main

import (
	"strings"
	"sync"
)

// browserRuntimeRegistry owns one gate per admitted runtime. Only the trusted
// supervisor may register or retire a runtime; never expose these methods to
// request data. A stopped entry retains its reservation until confirmed drain.
type browserRuntimeRegistry struct {
	mu      sync.Mutex
	entries map[string]*browserRuntimeEntry
}

type browserRuntimeEntry struct {
	target browserViewTarget
	gate   *browserViewGate
}

func (r *browserRuntimeRegistry) register(target browserViewTarget, sessions sessionStore, authorize browserViewAuthorizer) (*browserRuntimeEntry, error) {
	if r == nil || target.Claim.ID != strings.ToLower(target.Claim.ID) ||
		target.Claim.Reservation != strings.ToLower(target.Claim.Reservation) {
		return nil, errBrowserNode
	}
	gate, err := newBrowserViewGate(target, sessions, authorize)
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, existing := range r.entries {
		if existing.target.Claim.Reservation == target.Claim.Reservation ||
			existing.target.Grant == target.Grant {
			return nil, errBrowserNode
		}
	}
	if r.entries == nil {
		r.entries = make(map[string]*browserRuntimeEntry)
	}
	entry := &browserRuntimeEntry{target: target, gate: gate}
	r.entries[target.Claim.Reservation] = entry
	return entry, nil
}

// A lookup must supply the full trusted binding, not just a reservation ID.
// The gate still independently authorizes each viewer and input operation.
func (r *browserRuntimeRegistry) lookup(target browserViewTarget) (*browserViewGate, error) {
	if r == nil {
		return nil, errBrowserNode
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	entry := r.entries[target.Claim.Reservation]
	if entry == nil || entry.target != target {
		return nil, errBrowserNode
	}
	entry.gate.mu.Lock()
	defer entry.gate.mu.Unlock()
	if entry.gate.stopped {
		return nil, errBrowserNode
	}
	return entry.gate, nil
}

func (r *browserRuntimeRegistry) stop(entry *browserRuntimeEntry) error {
	if r == nil || entry == nil {
		return errBrowserNode
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.entries[entry.target.Claim.Reservation] != entry {
		return errBrowserNode
	}
	entry.gate.stop()
	return nil
}

// Only the trusted supervisor calls this after independent confirmation that
// the process tree has stopped. A failed stop must retain the registry entry.
// All viewer transports must also have acknowledged drain.
func (r *browserRuntimeRegistry) finishStopped(entry *browserRuntimeEntry) error {
	if r == nil || entry == nil {
		return errBrowserNode
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.entries[entry.target.Claim.Reservation] != entry {
		return errBrowserNode
	}
	entry.gate.mu.Lock()
	defer entry.gate.mu.Unlock()
	if !entry.gate.stopped || len(entry.gate.views) != 0 || entry.gate.controller != nil {
		return errBrowserNode
	}
	delete(r.entries, entry.target.Claim.Reservation)
	return nil
}
