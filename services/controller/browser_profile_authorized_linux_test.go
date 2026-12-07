package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func TestAuthorizedBrowserProfileTLS(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	token, err := newBrowserCredential()
	if err != nil {
		t.Fatal(err)
	}
	in := browserProfileRequest{ID: "00000000-0000-4000-8000-000000008710", Generation: 1, Reservation: "00000000-0000-4000-8000-000000008711", Fence: 2}
	grant := browserProfileGrant{Tenant: "00000000-0000-4000-8000-000000008712", Profile: "00000000-0000-4000-8000-000000008713"}
	var calls atomic.Int32
	var denyAt atomic.Int32
	h := browserProfileHandler(func(_ context.Context, got browserProfileRequest, credential string) (browserProfileGrant, error) {
		n := calls.Add(1)
		if got != in || credential != token || n == denyAt.Load() {
			return browserProfileGrant{}, errBrowserNode
		}
		return grant, nil
	})
	server := httptest.NewUnstartedServer(h)
	server.TLS = &tls.Config{MinVersion: tls.VersionTLS13}
	server.StartTLS()
	defer server.Close()
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	check, err := newBrowserProfileClient(server.URL, roots)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	reject := func(c browserProfileChecker, request browserProfileRequest) {
		t.Helper()
		if hold, err := acquireAuthorizedBrowserProfile(ctx, root, request, token, c); err == nil {
			hold.close()
			t.Fatal("unexpected authorized hold")
		}
	}
	untrusted, err := newBrowserProfileClient(server.URL, x509.NewCertPool())
	if err != nil {
		t.Fatal(err)
	}
	reject(untrusted, in)
	wrong := in
	wrong.Fence++
	reject(check, wrong)
	if _, err := os.Stat(filepath.Join(root, grant.Tenant)); !os.IsNotExist(err) {
		t.Fatal("unauthorized request touched disk")
	}
	denyAt.Store(calls.Load() + 2)
	reject(check, in)
	denyAt.Store(0)
	hold, err := acquireAuthorizedBrowserProfile(ctx, root, in, token, check)
	if err != nil {
		t.Fatal(err)
	}
	reject(check, in)
	if err := hold.close(); err != nil {
		t.Fatal(err)
	}
	hold, err = acquireAuthorizedBrowserProfile(ctx, root, in, token, check)
	if err != nil {
		t.Fatal(err)
	}
	if err := hold.close(); err != nil {
		t.Fatal(err)
	}
}

func TestBrowserProfileClientRejectsRedirect(t *testing.T) {
	var reached atomic.Bool
	dest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached.Store(true)
	}))
	defer dest.Close()
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, dest.URL, http.StatusTemporaryRedirect)
	}))
	server.TLS = &tls.Config{MinVersion: tls.VersionTLS13}
	server.StartTLS()
	defer server.Close()
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	check, err := newBrowserProfileClient(server.URL, roots)
	if err != nil {
		t.Fatal(err)
	}
	token, err := newBrowserCredential()
	if err != nil {
		t.Fatal(err)
	}
	in := browserProfileRequest{ID: "00000000-0000-4000-8000-000000008710", Generation: 1, Reservation: "00000000-0000-4000-8000-000000008711", Fence: 2}
	if _, err := check(context.Background(), in, token); err == nil || reached.Load() {
		t.Fatal("redirect accepted")
	}
	if _, err := newBrowserProfileClient(dest.URL, roots); err == nil {
		t.Fatal("plain HTTP accepted")
	}
}
