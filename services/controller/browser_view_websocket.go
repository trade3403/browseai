package main

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/coder/websocket"
)

const browserViewWSPath = "/browser/view/ws"
const browserControlWSPath = "/browser/control/ws"
const browserViewCookie = "__Host-browseai-view"
const browserViewWSLimit = 64 * 1024

// The trusted runtime owner supplies a prebound backend factory. Neither
// an address nor a target identity may be selected from the HTTP request.
// The factory must honor cancellation and close any partially opened peer.
type browserViewBackend func(context.Context, browserViewTarget) (net.Conn, error)

// This adapter is not registered on a public listener. A future trusted
// session issuer must set the host-only cookie with Secure, HttpOnly,
// SameSite=Strict and Path=/, and the runtime registry must own the gate.
// Never accept a session token from the URL, subprotocol or message body.
func newBrowserViewWebSocketHandler(lifetime context.Context, origin string, gate *browserViewGate, backend browserViewBackend) (http.Handler, error) {
	return newBrowserWebSocketModeHandler(lifetime, origin, gate, backend, nil)
}

// Manual control is opt-in at trusted handler construction, not via a
// client flag. The backend must support input and the owner must provide
// a verified input reset. This handler is not mounted in production.
func newBrowserControlWebSocketHandler(lifetime context.Context, origin string, gate *browserViewGate, backend browserViewBackend, reset browserControlReset) (http.Handler, error) {
	if reset == nil {
		return nil, errBrowserNode
	}
	return newBrowserWebSocketModeHandler(lifetime, origin, gate, backend, reset)
}

func newBrowserWebSocketModeHandler(lifetime context.Context, origin string, gate *browserViewGate, backend browserViewBackend, reset browserControlReset) (http.Handler, error) {
	return newBrowserWebSocketCookieHandler(lifetime, origin, gate, backend, reset, browserViewCookie)
}

func newBrowserWebSocketCookieHandler(lifetime context.Context, origin string, gate *browserViewGate, backend browserViewBackend, reset browserControlReset, cookieName string) (http.Handler, error) {
	if cookieName != browserViewCookie && (cookieName != sessionCookie || reset != nil) {
		return nil, errBrowserNode
	}
	control := reset != nil
	path := browserViewWSPath
	if control {
		path = browserControlWSPath
	}
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" ||
		origin != "https://"+u.Host || lifetime == nil || gate == nil || backend == nil {
		return nil, errBrowserNode
	}
	pending := make(chan struct{}, browserViewLimit)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.URL.Path != path || r.URL.RawPath != "" {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		origins := r.Header.Values("Origin")
		if lifetime.Err() != nil || r.TLS == nil || r.TLS.Version < tls.VersionTLS13 ||
			r.Host != u.Host || len(origins) != 1 || origins[0] != origin ||
			r.URL.RawQuery != "" || r.URL.ForceQuery || len(r.Header.Values("Authorization")) != 0 ||
			r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		protocols := r.Header.Values("Sec-WebSocket-Protocol")
		if len(protocols) > 1 || len(protocols) == 1 && protocols[0] != "binary" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		var token string
		count := 0
		for _, cookie := range r.Cookies() {
			if cookie.Name == cookieName {
				token = cookie.Value
				count++
			}
		}
		if _, err := digestSession(token); count != 1 || err != nil {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		select {
		case pending <- struct{}{}:
		default:
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		defer func() { <-pending }()
		// Do not upgrade or allocate a backend before authorization.
		admission, cancelAdmission := context.WithTimeout(r.Context(), 3*time.Second)
		view, err := gate.open(admission, token)
		cancelAdmission()
		if err != nil {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		acquired := false
		defer func() {
			if acquired {
				// All later transport defers have drained before reset.
				_ = finishBrowserControl(gate, view, reset)
			} else {
				gate.revoke(view)
				_ = gate.finishDrained(view)
			}
		}()
		if control {
			approval, cancelApproval := context.WithTimeout(r.Context(), 3*time.Second)
			err := gate.acquireControl(approval, view)
			cancelApproval()
			if err != nil {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			acquired = true
		}
		// The explicit Origin check above is stricter than the library's
		// default. Do not enable cross-origin or compression exceptions.
		ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{
			Subprotocols:    []string{"binary"},
			CompressionMode: websocket.CompressionDisabled,
		})
		if err != nil {
			return
		}
		defer ws.CloseNow()
		run, cancel := context.WithTimeout(lifetime, 15*time.Minute)
		defer cancel()
		// Hijacked HTTP request contexts are not the transport lifetime.
		// Tie backend establishment to both runtime loss and view revocation.
		watched := make(chan struct{})
		go func() {
			defer close(watched)
			select {
			case <-view.closed:
				cancel()
			case <-run.Done():
			}
		}()
		defer func() {
			cancel()
			<-watched
		}()
		client := websocket.NetConn(run, ws, websocket.MessageBinary)
		// NetConn disables the library's default read limit. Reinstate it
		// before the first read. Outbound RFB chunks are bounded separately.
		ws.SetReadLimit(browserViewWSLimit)
		defer client.Close()
		if gate.validate(run, view, control) != nil {
			return
		}
		connect, cancelConnect := context.WithTimeout(run, 3*time.Second)
		peer, err := backend(connect, gate.target)
		connectErr := connect.Err()
		cancelConnect()
		if peer != nil {
			defer peer.Close()
		}
		if err != nil || connectErr != nil || peer == nil || gate.validate(run, view, control) != nil {
			return
		}
		_ = relayBrowserRFBMode(run, gate, view, client, peer, control)
	}), nil
}
