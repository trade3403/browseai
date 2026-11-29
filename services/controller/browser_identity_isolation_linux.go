package main

import (
	"os"
	"syscall"
)

// Runtime identities are provisioned by a trusted operator, never by a
// tenant. This helper does not launch processes or allocate system accounts.
type browserRuntimeIdentity struct {
	UID uint32
	GID uint32
}

func browserRuntimeCredential(id browserRuntimeIdentity) (*syscall.Credential, error) {
	if id.UID < 1000 || id.GID < 1000 || id.UID == ^uint32(0) || id.GID == ^uint32(0) ||
		id.UID == uint32(os.Geteuid()) || id.GID == uint32(os.Getegid()) {
		return nil, errBrowserNode
	}
	return &syscall.Credential{Uid: id.UID, Gid: id.GID, Groups: []uint32{}}, nil
}

// Validate the entire trusted allocation snapshot. Sharing either a UID
// or a primary GID across profiles is rejected, including within a tenant.
func validateBrowserRuntimeIdentities(ids []browserRuntimeIdentity) error {
	if len(ids) == 0 || len(ids) > 256 {
		return errBrowserNode
	}
	uids := make(map[uint32]bool, len(ids))
	gids := make(map[uint32]bool, len(ids))
	for _, id := range ids {
		if _, err := browserRuntimeCredential(id); err != nil || uids[id.UID] || gids[id.GID] {
			return errBrowserNode
		}
		uids[id.UID] = true
		gids[id.GID] = true
	}
	return nil
}
