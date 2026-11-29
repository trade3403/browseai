package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBrowserProfileHTTP(t *testing.T) {
	const id = "00000000-0000-4000-8000-000000008501"
	const reservation = "00000000-0000-4000-8000-000000008502"
	token, err := newBrowserCredential()
	if err != nil {
		t.Fatal(err)
	}
	in := browserProfileRequest{ID: id, Generation: 1, Reservation: reservation, Fence: 2}
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	grant := browserProfileGrant{Tenant: id, Profile: reservation}
	h := browserProfileHandler(func(_ context.Context, got browserProfileRequest, credential string) (browserProfileGrant, error) {
		if got != in || credential != token {
			return browserProfileGrant{}, errBrowserNode
		}
		return grant, nil
	})
	for _, tc := range []struct {
		name, method, path, body, token string
		version                         uint16
		want                            int
	}{
		{"ok", "POST", "/node/profile/check", string(raw), token, tls.VersionTLS13, 200},
		{"plain", "POST", "/node/profile/check", string(raw), token, 0, 403},
		{"old TLS", "POST", "/node/profile/check", string(raw), token, tls.VersionTLS12, 403},
		{"query", "POST", "/node/profile/check?x=1", string(raw), token, tls.VersionTLS13, 403},
		{"method", "GET", "/node/profile/check", string(raw), token, tls.VersionTLS13, 405},
		{"path", "POST", "/other", string(raw), token, tls.VersionTLS13, 404},
		{"credential", "POST", "/node/profile/check", string(raw), "bad", tls.VersionTLS13, 403},
		{"body", "POST", "/node/profile/check", "{}", token, tls.VersionTLS13, 400},
		{"trailing", "POST", "/node/profile/check", string(raw) + "{}", token, tls.VersionTLS13, 400},
		{"large", "POST", "/node/profile/check", strings.Repeat(" ", 3000) + string(raw), token, tls.VersionTLS13, 400},
		{"fence", "POST", "/node/profile/check", strings.Replace(string(raw), "\"fence\":2", "\"fence\":3", 1), token, tls.VersionTLS13, 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			if tc.version != 0 {
				r.TLS = &tls.ConnectionState{Version: tc.version}
			}
			r.Header.Set("Authorization", "Bearer "+tc.token)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != tc.want || w.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("status=%d want=%d", w.Code, tc.want)
			}
			if tc.want == http.StatusOK {
				var got browserProfileGrant
				if json.Unmarshal(w.Body.Bytes(), &got) != nil || got != grant {
					t.Fatal("grant mismatch")
				}
			} else if w.Body.Len() != 0 && tc.want != 404 {
				t.Fatal("unexpected error body")
			}
		})
	}
}
