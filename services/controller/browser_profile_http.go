package main

import (
	"context"
	"crypto/tls"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"
)

type browserProfileRequest struct {
	ID          string `json:"node_id"`
	Generation  int64  `json:"generation"`
	Reservation string `json:"reservation_id"`
	Fence       int64  `json:"fence"`
}

type browserProfileGrant struct {
	Tenant  string `json:"tenant_id"`
	Profile string `json:"profile_id"`
}

type browserProfileChecker func(context.Context, browserProfileRequest, string) (browserProfileGrant, error)

func validBrowserProfileRequest(in browserProfileRequest) bool {
	return resourceUUID.MatchString(in.ID) && resourceUUID.MatchString(in.Reservation) && in.Generation > 0 && in.Fence > 0
}

func validBrowserProfileGrant(g browserProfileGrant) bool {
	return resourceUUID.MatchString(g.Tenant) && resourceUUID.MatchString(g.Profile) &&
		g.Tenant == strings.ToLower(g.Tenant) && g.Profile == strings.ToLower(g.Profile)
}

func browserProfileHandler(check browserProfileChecker) http.Handler {
	slots := make(chan struct{}, 8)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.URL.Path != "/node/profile/check" {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		_, err := browserCredentialDigest(token)
		if r.TLS == nil || r.TLS.Version < tls.VersionTLS13 || r.URL.RawQuery != "" ||
			check == nil || !ok || err != nil || len(r.Header.Values("Authorization")) != 1 {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 2048)
		defer r.Body.Close()
		var in browserProfileRequest
		d := json.NewDecoder(r.Body)
		d.DisallowUnknownFields()
		if d.Decode(&in) != nil || d.Decode(new(any)) != io.EOF || !validBrowserProfileRequest(in) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		grant, err := check(ctx, in, token)
		if err != nil || ctx.Err() != nil || !validBrowserProfileGrant(grant) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(grant)
	})
}

func browserNodeHTTPHandler(db *sql.DB) http.Handler {
	heartbeat := browserDatabaseHeartbeatHandler(db)
	profile := browserProfileHandler(func(ctx context.Context, in browserProfileRequest, token string) (browserProfileGrant, error) {
		var grant browserProfileGrant
		digest, err := browserCredentialDigest(token)
		if err != nil || db == nil {
			return grant, errBrowserNode
		}
		err = db.QueryRowContext(ctx, "SELECT tenant_id,profile_id FROM browseai.check_browser_profile_claim($1,$2,$3,$4,$5)",
			in.ID, in.Generation, digest[:], in.Reservation, in.Fence).Scan(&grant.Tenant, &grant.Profile)
		if err != nil {
			return browserProfileGrant{}, errBrowserNode
		}
		return grant, nil
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/node/profile/check" {
			profile.ServeHTTP(w, r)
			return
		}
		heartbeat.ServeHTTP(w, r)
	})
}
