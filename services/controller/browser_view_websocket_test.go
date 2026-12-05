package main

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func browserWSFixtureServer(t *testing.T, ctx context.Context, gate *browserViewGate, backend browserViewBackend) (*httptest.Server, string, <-chan struct{}) {
	t.Helper()
	var handler http.Handler
	returned := make(chan struct{}, 32)
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler.ServeHTTP(w, r)
		returned <- struct{}{}
	}))
	origin := "https://" + server.Listener.Addr().String()
	var err error
	handler, err = newBrowserViewWebSocketHandler(ctx, origin, gate, backend)
	if err != nil {
		server.Close()
		t.Fatal(err)
	}
	server.TLS = &tls.Config{MinVersion: tls.VersionTLS13}
	server.StartTLS()
	t.Cleanup(server.Close)
	return server, origin, returned
}

func browserWSFixtureDial(ctx context.Context, server *httptest.Server, origin, token, suffix, protocol string) (*websocket.Conn, *http.Response, error) {
	header := make(http.Header)
	if origin != "" {
		header.Set("Origin", origin)
	}
	if token != "" {
		header.Set("Cookie", browserViewCookie+"="+token)
	}
	options := &websocket.DialOptions{HTTPClient: server.Client(), HTTPHeader: header}
	if protocol != "" {
		options.Subprotocols = []string{protocol}
	}
	return websocket.Dial(ctx, "wss"+strings.TrimPrefix(server.URL, "https")+browserViewWSPath+suffix, options)
}

func TestBrowserViewWebSocketRejectsBeforeBackend(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	sessions, target, one, _, other := browserViewFixture(t)
	gate, err := newBrowserViewGate(target, sessions, func(context.Context, principal, browserViewTarget, bool) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	defer gate.stop()
	var calls atomic.Int32
	backend := func(context.Context, browserViewTarget) (net.Conn, error) {
		calls.Add(1)
		return nil, errBrowserNode
	}
	server, origin, returned := browserWSFixtureServer(t, ctx, gate, backend)
	for _, item := range []struct {
		origin, token, suffix, protocol string
	}{
		{"", one, "", "binary"},
		{"https://untrusted.example", one, "", "binary"},
		{strings.Replace(origin, "https:", "http:", 1), one, "", "binary"},
		{origin, "", "", "binary"},
		{origin, "invalid", "", "binary"},
		{origin, other, "", "binary"},
		{origin, one, "?token=anything", "binary"},
		{origin, one, "", "other"},
	} {
		ws, response, err := browserWSFixtureDial(ctx, server, item.origin, item.token, item.suffix, item.protocol)
		if ws != nil {
			ws.CloseNow()
		}
		if err == nil || response == nil || response.StatusCode != http.StatusForbidden {
			t.Fatal("unexpected upgrade or rejection status", err)
		}
		<-returned
	}
	handler, err := newBrowserViewWebSocketHandler(ctx, origin, gate, backend)
	if err != nil {
		t.Fatal(err)
	}
	for _, version := range []uint16{0, tls.VersionTLS12, tls.VersionTLS13} {
		r := httptest.NewRequest(http.MethodGet, origin+browserViewWSPath, nil)
		r.Header.Set("Origin", origin)
		r.Header.Set("Cookie", browserViewCookie+"="+one)
		if version == 0 {
			r.TLS = nil
		} else {
			r.TLS = &tls.ConnectionState{Version: version}
		}
		if version == tls.VersionTLS13 {
			// Duplicate authentication cookies are ambiguous.
			r.Header.Add("Cookie", browserViewCookie+"="+one)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != http.StatusForbidden {
			t.Fatal("insecure or ambiguous authentication accepted", w.Code)
		}
	}
	if calls.Load() != 0 {
		t.Fatal("rejected request opened a backend")
	}
}

func TestBrowserViewWebSocketRelay(t *testing.T) {
	for _, mode := range []string{"logout", "keyboard", "text", "oversize", "runtime_stop"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			sessions, target, token, _, _ := browserViewFixture(t)
			gate, err := newBrowserViewGate(target, sessions, func(context.Context, principal, browserViewTarget, bool) error { return nil })
			if err != nil {
				t.Fatal(err)
			}
			defer gate.stop()
			peerDone := make(chan error, 1)
			request := []byte{3, 0, 0, 0, 0, 0, 0, 1, 0, 1}
			frame := []byte{0, 0, 0, 1, 0, 0, 0, 0, 0, 1, 0, 1, 0, 0, 0, 0, 255, 0, 0, 0}
			var calls atomic.Int32
			backend := func(_ context.Context, got browserViewTarget) (net.Conn, error) {
				if got != target || calls.Add(1) != 1 {
					return nil, errBrowserNode
				}
				back, peer := net.Pipe()
				_ = peer.SetDeadline(time.Now().Add(8 * time.Second))
				go func() {
					defer peer.Close()
					if browserRFBFixtureExchange(peer, []byte(browserRFBVersion), []byte(browserRFBVersion)) != nil ||
						browserRFBFixtureExchange(peer, []byte{1, 1}, []byte{1}) != nil ||
						browserRFBFixtureExchange(peer, []byte{0, 0, 0, 0}, []byte{1}) != nil ||
						browserRFBFixtureExchange(peer, browserRFBFixtureInit(), request) != nil ||
						browserRFBWrite(peer, frame) != nil {
						peerDone <- errBrowserNode
						return
					}
					var extra [1]byte
					n, err := peer.Read(extra[:])
					if n != 0 || err != io.EOF {
						peerDone <- errBrowserNode
						return
					}
					peerDone <- nil
				}()
				return back, nil
			}
			server, origin, returned := browserWSFixtureServer(t, ctx, gate, backend)
			ws, _, err := browserWSFixtureDial(ctx, server, origin, token, "", "binary")
			if err != nil {
				t.Fatal("TLS WebSocket handshake failed", err)
			}
			defer ws.CloseNow()
			if ws.Subprotocol() != "binary" {
				t.Fatal("binary subprotocol was not negotiated")
			}
			client := websocket.NetConn(ctx, ws, websocket.MessageBinary)
			_ = client.SetDeadline(time.Now().Add(8 * time.Second))
			if browserRFBFixtureExchange(client, nil, []byte(browserRFBVersion)) != nil ||
				browserRFBFixtureExchange(client, []byte(browserRFBVersion), []byte{1, 1}) != nil ||
				browserRFBFixtureExchange(client, []byte{1}, []byte{0, 0, 0, 0}) != nil ||
				browserRFBFixtureExchange(client, []byte{1}, browserRFBFixtureInit()) != nil ||
				browserRFBFixtureExchange(client, request, frame) != nil {
				t.Fatal("RFB relay over TLS WebSocket failed")
			}
			switch mode {
			case "logout":
				if (sessionService{store: sessions}).logout(ctx, token) != nil {
					t.Fatal("logout failed")
				}
			case "keyboard":
				if _, err := client.Write([]byte{4, 1, 0, 0, 0, 0, 0, 65}); err != nil {
					t.Fatal(err)
				}
			case "text":
				_ = ws.Write(ctx, websocket.MessageText, []byte("not binary"))
			case "oversize":
				_ = ws.Write(ctx, websocket.MessageBinary, make([]byte, browserViewWSLimit+1))
			case "runtime_stop":
				gate.stop()
			}
			// Closing the real transport must also close the private backend.
			// A read may report a WebSocket close status rather than io.EOF.
			var extra [1]byte
			if n, err := client.Read(extra[:]); n != 0 || err == nil {
				t.Fatal("revoked or invalid client remained connected")
			}
			select {
			case err := <-peerDone:
				if err != nil {
					t.Fatal("denied request leaked to the backend")
				}
			case <-ctx.Done():
				t.Fatal("backend did not drain")
			}
			select {
			case <-returned:
			case <-ctx.Done():
				t.Fatal("WebSocket handler did not drain")
			}
			gate.mu.Lock()
			views := len(gate.views)
			gate.mu.Unlock()
			if views != 0 || calls.Load() != 1 {
				t.Fatal("viewer slot not reclaimed")
			}
		})
	}
}
