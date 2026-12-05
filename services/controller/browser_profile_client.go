package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"time"
)

// Only a trusted operator-configured HTTPS origin is accepted. Redirects,
// environment proxies and insecure TLS are not supported.
func newBrowserProfileClient(origin string, roots *x509.CertPool) (browserProfileChecker, error) {
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		(u.Path != "" && u.Path != "/") || u.RawPath != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" {
		return nil, errBrowserNode
	}
	u.Path = "/node/profile/check"
	var pool *x509.CertPool
	if roots != nil {
		pool = roots.Clone()
	}
	transport := &http.Transport{
		TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: pool},
		DisableKeepAlives:      true,
		TLSHandshakeTimeout:    3 * time.Second,
		ResponseHeaderTimeout:  5 * time.Second,
		MaxResponseHeaderBytes: 8192,
	}
	client := &http.Client{
		Transport:     transport,
		Timeout:       8 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return func(ctx context.Context, in browserProfileRequest, token string) (browserProfileGrant, error) {
		var grant browserProfileGrant
		if _, err := browserCredentialDigest(token); err != nil || !validBrowserProfileRequest(in) || ctx.Err() != nil {
			return grant, errBrowserNode
		}
		raw, err := json.Marshal(in)
		if err != nil {
			return grant, errBrowserNode
		}
		r, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(raw))
		if err != nil {
			return grant, errBrowserNode
		}
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(r)
		if err != nil {
			return grant, errBrowserNode
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK || resp.TLS == nil || resp.TLS.Version < tls.VersionTLS13 {
			return grant, errBrowserNode
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, 2049))
		if err != nil || len(body) > 2048 {
			return grant, errBrowserNode
		}
		d := json.NewDecoder(bytes.NewReader(body))
		d.DisallowUnknownFields()
		if d.Decode(&grant) != nil || d.Decode(new(any)) != io.EOF || !validBrowserProfileGrant(grant) || ctx.Err() != nil {
			return browserProfileGrant{}, errBrowserNode
		}
		return grant, nil
	}, nil
}
