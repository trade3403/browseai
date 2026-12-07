package main

import (
	"context"
	"os"
)

// A runtime directory is held together with its separate control lock.
// This is a preparation primitive, not permission to launch a process.
type authorizedBrowserRuntime struct {
	hold  *browserProfileHold
	dir   *os.File
	grant browserProfileGrant
}

func acquireAuthorizedBrowserRuntime(ctx context.Context, controlRoot, runtimeRoot string, in browserProfileRequest, token string, check browserProfileChecker, identities *browserRuntimeMap) (*authorizedBrowserRuntime, error) {
	var grant browserProfileGrant
	boundCheck := func(ctx context.Context, req browserProfileRequest, credential string) (browserProfileGrant, error) {
		if check == nil {
			return browserProfileGrant{}, errBrowserNode
		}
		g, err := check(ctx, req, credential)
		if err != nil || !validBrowserProfileGrant(g) {
			return browserProfileGrant{}, errBrowserNode
		}
		if _, err := identities.resolve(g); err != nil {
			return browserProfileGrant{}, errBrowserNode
		}
		grant = g
		return g, nil
	}
	hold, err := acquireAuthorizedBrowserProfile(ctx, controlRoot, in, token, boundCheck)
	if err != nil {
		return nil, errBrowserNode
	}
	dir, err := openBrowserRuntimeDir(runtimeRoot, grant, identities)
	if err != nil {
		_ = hold.close()
		return nil, errBrowserNode
	}
	last, err := check(ctx, in, token)
	if err != nil || last != grant || ctx.Err() != nil {
		_ = dir.Close()
		_ = hold.close()
		return nil, errBrowserNode
	}
	return &authorizedBrowserRuntime{hold: hold, dir: dir, grant: grant}, nil
}

// Release only after all runtime users have stopped. No process is managed here.
func (h *authorizedBrowserRuntime) close() error {
	if h == nil || h.hold == nil || h.dir == nil {
		return errBrowserNode
	}
	dirErr := h.dir.Close()
	holdErr := h.hold.close()
	h.dir, h.hold = nil, nil
	if dirErr != nil || holdErr != nil {
		return errBrowserNode
	}
	return nil
}
