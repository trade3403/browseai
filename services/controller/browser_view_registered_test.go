package main

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRegisteredBrowserViewHandlerRejectsUnauthorized(t *testing.T) {
	ctx := context.Background()
	sessions, target, owner, other, foreign := browserViewFixture(t)
	p, err := (sessionService{store: sessions}).authenticate(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	var registry browserRuntimeRegistry
	entry, err := registry.register(target, sessions, browserOwnerAuthorizer(func(_ context.Context, got principal, binding browserViewTarget) (bool, error) {
		return got == p && binding == target, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	handler, err := newRegisteredBrowserViewHandler(ctx, "https://example.test", &registry, entry, func(context.Context, browserViewTarget) (net.Conn, error) {
		t.Error("unauthorized request opened backend")
		return nil, errBrowserNode
	})
	if err != nil {
		t.Fatal(err)
	}
	request := func(token, cookie, path string) int {
		r := httptest.NewRequest(http.MethodGet, "https://example.test"+path, nil)
		r.TLS = &tls.ConnectionState{Version: tls.VersionTLS13}
		r.Header.Set("Origin", "https://example.test")
		if token != "" {
			r.AddCookie(&http.Cookie{Name: cookie, Value: token})
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w.Code
	}
	for _, token := range []string{"", other, foreign} {
		if request(token, sessionCookie, browserViewWSPath) != http.StatusForbidden {
			t.Fatal("nonowner request accepted")
		}
	}
	if request(owner, browserViewCookie, browserViewWSPath) != http.StatusForbidden {
		t.Fatal("alternate credential accepted")
	}
	if request(owner, sessionCookie, browserViewWSPath+"?target=other") != http.StatusForbidden {
		t.Fatal("client-selected target accepted")
	}
	if registry.stop(entry) != nil || registry.finishStopped(entry) != nil {
		t.Fatal("cleanup failed")
	}
	replacement, err := registry.register(target, sessions, browserOwnerAuthorizer(func(context.Context, principal, browserViewTarget) (bool, error) {
		return true, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	if request(owner, sessionCookie, browserViewWSPath) != http.StatusForbidden {
		t.Fatal("stale route attached to replacement")
	}
	if registry.stop(replacement) != nil || registry.finishStopped(replacement) != nil {
		t.Fatal("replacement cleanup failed")
	}
}
