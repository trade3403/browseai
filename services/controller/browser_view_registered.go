package main

import (
	"context"
	"net/http"
)

// The trusted runtime owner constructs one read-only route for an exact
// registered launch. Use the normal authenticated session cookie, never a
// second client-issued credential. Backend selection stays server-side.
// This adapter is not yet mounted by the production controller.
func newRegisteredBrowserViewHandler(lifetime context.Context, origin string, registry *browserRuntimeRegistry, entry *browserRuntimeEntry, backend browserViewBackend) (http.Handler, error) {
	if registry == nil || entry == nil {
		return nil, errBrowserNode
	}
	gate, err := registry.lookup(entry.target)
	if err != nil || gate != entry.gate {
		return nil, errBrowserNode
	}
	handler, err := newBrowserWebSocketCookieHandler(lifetime, origin, gate, backend, nil, sessionCookie)
	if err != nil {
		return nil, err
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		current, err := registry.lookup(entry.target)
		if err != nil || current != gate {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		handler.ServeHTTP(w, r)
	}), nil
}
