package main

import (
	"os"
	"testing"
)

func TestBrowserRuntimeMap(t *testing.T) {
	a := browserProfileGrant{Tenant: "00000000-0000-4000-8000-000000008730", Profile: "00000000-0000-4000-8000-000000008731"}
	b := browserProfileGrant{Tenant: "00000000-0000-4000-8000-000000008732", Profile: a.Profile}
	first := browserRuntimeIdentity{UID: 42001, GID: 42001}
	second := browserRuntimeIdentity{UID: 42002, GID: 42002}
	for first.UID == uint32(os.Geteuid()) || first.GID == uint32(os.Getegid()) ||
		second.UID == uint32(os.Geteuid()) || second.GID == uint32(os.Getegid()) {
		first.UID += 2
		first.GID += 2
		second.UID += 2
		second.GID += 2
	}
	entries := []browserRuntimeBinding{{Grant: a, Identity: first}, {Grant: b, Identity: second}}
	m, err := newBrowserRuntimeMap(entries)
	if err != nil {
		t.Fatal(err)
	}
	entries[0].Identity = second
	for _, binding := range []browserRuntimeBinding{{Grant: a, Identity: first}, {Grant: b, Identity: second}} {
		got, err := m.resolve(binding.Grant)
		if err != nil || got != binding.Identity {
			t.Fatal("binding mismatch", err)
		}
	}
	for _, grant := range []browserProfileGrant{{}, {Tenant: a.Tenant, Profile: b.Tenant}} {
		if _, err := m.resolve(grant); err == nil {
			t.Fatal("unprovisioned profile accepted")
		}
	}
	var absent *browserRuntimeMap
	if _, err := absent.resolve(a); err == nil {
		t.Fatal("nil mapping accepted")
	}
	for _, invalid := range [][]browserRuntimeBinding{
		nil,
		make([]browserRuntimeBinding, 257),
		{{Grant: browserProfileGrant{}, Identity: first}},
		{{Grant: a, Identity: first}, {Grant: a, Identity: second}},
		{{Grant: a, Identity: first}, {Grant: b, Identity: first}},
		{{Grant: a, Identity: browserRuntimeIdentity{}}},
	} {
		if _, err := newBrowserRuntimeMap(invalid); err == nil {
			t.Fatal("unsafe mapping accepted")
		}
	}
}
