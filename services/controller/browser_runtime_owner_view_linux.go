package main

import (
	"context"
	"database/sql"
	"net/http"
)

// Construct an owner-only view route from the actual supervised launch.
// The backend is supplied by the trusted runtime owner, not the request.
// No production listener is opened by this operation. If route construction
// fails after registration, the scope retains ownership until normal teardown.
func (s *browserRuntimeScope) registerOwnerView(lifetime context.Context, origin string, registry *browserRuntimeRegistry, db *sql.DB, backend browserViewBackend) (http.Handler, error) {
	if lifetime == nil || lifetime.Err() != nil || backend == nil || db == nil || registry == nil {
		return nil, errBrowserNode
	}
	if err := authDatabaseReady(lifetime, db); err != nil {
		return nil, errBrowserNode
	}
	entry, err := s.registerLiveRuntime(registry, sqlSessionStore{db}, newBrowserOwnerAuthorizer(db))
	if err != nil {
		return nil, err
	}
	handler, err := newRegisteredBrowserViewHandler(lifetime, origin, registry, entry, backend)
	if err != nil {
		_ = registry.stop(entry)
		return nil, errBrowserNode
	}
	return handler, nil
}
