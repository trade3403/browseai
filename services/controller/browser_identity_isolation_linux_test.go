package main

import (
	"os"
	"testing"
)

func TestBrowserRuntimeIdentityPolicy(t *testing.T) {
	first := browserRuntimeIdentity{UID: 41001, GID: 41001}
	second := browserRuntimeIdentity{UID: 41002, GID: 41002}
	for first.UID == uint32(os.Geteuid()) || first.GID == uint32(os.Getegid()) ||
		second.UID == uint32(os.Geteuid()) || second.GID == uint32(os.Getegid()) {
		first.UID += 2
		first.GID += 2
		second.UID += 2
		second.GID += 2
	}
	cred, err := browserRuntimeCredential(first)
	if err != nil || cred == nil || cred.Uid != first.UID || cred.Gid != first.GID ||
		cred.NoSetGroups || cred.Groups == nil || len(cred.Groups) != 0 {
		t.Fatal("credential must drop supplementary groups", err)
	}
	if err := validateBrowserRuntimeIdentities([]browserRuntimeIdentity{first, second}); err != nil {
		t.Fatal(err)
	}
	for _, ids := range [][]browserRuntimeIdentity{
		nil,
		make([]browserRuntimeIdentity, 257),
		{{UID: 0, GID: first.GID}},
		{{UID: first.UID, GID: 0}},
		{{UID: 999, GID: first.GID}},
		{{UID: first.UID, GID: 999}},
		{{UID: ^uint32(0), GID: first.GID}},
		{{UID: first.UID, GID: ^uint32(0)}},
		{{UID: uint32(os.Geteuid()), GID: first.GID}},
		{{UID: first.UID, GID: uint32(os.Getegid())}},
		{first, first},
		{first, {UID: first.UID, GID: second.GID}},
		{first, {UID: second.UID, GID: first.GID}},
	} {
		if err := validateBrowserRuntimeIdentities(ids); err == nil {
			t.Fatal("unsafe identity allocation accepted")
		}
	}
}
