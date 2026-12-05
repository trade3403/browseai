package main

import (
	"bytes"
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

func TestBrowserRFBControlRequests(t *testing.T) {
	for _, msg := range [][]byte{
		{4, 1, 0, 0, 0, 0, 0, 65},
		{4, 0, 0, 0, 0, 0, 0, 65},
		{5, 1, 0, 19, 0, 9},
		{5, 0, 0, 19, 0, 9},
		{3, 0, 0, 0, 0, 0, 0, 1, 0, 1},
	} {
		got, err := browserRFBReadControlRequest(bytes.NewReader(msg), 20, 10)
		if err != nil || !bytes.Equal(got, msg) {
			t.Fatal("valid standard control request rejected", err)
		}
	}
	for _, msg := range [][]byte{
		{4, 2, 0, 0, 0, 0, 0, 65},
		{4, 1, 1, 0, 0, 0, 0, 65},
		{4, 1, 0, 0, 0, 0, 0, 0},
		{4, 1},
		{5, 128, 0, 1, 0, 1},
		{5, 1, 0, 20, 0, 9},
		{5, 1, 0, 19, 0, 10},
		{5, 1},
		{6}, {150}, {251}, {255},
	} {
		if got, err := browserRFBReadControlRequest(bytes.NewReader(msg), 20, 10); err == nil || got != nil {
			t.Fatal("malformed or unsupported control request accepted")
		}
	}
	if _, err := browserRFBReadControlRequest(bytes.NewReader([]byte{5, 0, 0, 0, 0, 0}), 0, 10); err == nil {
		t.Fatal("invalid desktop size accepted")
	}
}

// A TLS WebSocket with a synthetic private RFB peer. Real input injection
// and verified runtime reset are intentionally not claimed by this test.
func TestBrowserControlWebSocketHandoff(t *testing.T) {
	for _, resetOK := range []bool{true, false} {
		name := "reset_failure"
		if resetOK {
			name = "confirmed_reset"
		}
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			sessions, target, one, two, other := browserViewFixture(t)
			var approved atomic.Bool
			gate, err := newBrowserViewGate(target, sessions, func(_ context.Context, _ principal, got browserViewTarget, control bool) error {
				if got != target || control && !approved.Load() {
					return errBrowserNode
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			defer gate.stop()
			keyDown := []byte{4, 1, 0, 0, 0, 0, 0, 65}
			keyUp := []byte{4, 0, 0, 0, 0, 0, 0, 65}
			pointer := []byte{5, 1, 0, 19, 0, 9}
			peerDone := make(chan error, 1)
			resetStarted := make(chan struct{})
			resetRelease := make(chan struct{})
			var backendCalls, resetCalls atomic.Int32
			backend := func(_ context.Context, got browserViewTarget) (net.Conn, error) {
				if got != target || backendCalls.Add(1) != 1 {
					return nil, errBrowserNode
				}
				back, peer := net.Pipe()
				_ = peer.SetDeadline(time.Now().Add(10 * time.Second))
				go func() {
					defer peer.Close()
					if browserRFBFixtureExchange(peer, []byte(browserRFBVersion), []byte(browserRFBVersion)) != nil ||
						browserRFBFixtureExchange(peer, []byte{1, 1}, []byte{1}) != nil ||
						browserRFBFixtureExchange(peer, []byte{0, 0, 0, 0}, []byte{1}) != nil ||
						browserRFBFixtureExchange(peer, browserRFBFixtureInit(), keyDown) != nil ||
						browserRFBFixtureExchange(peer, nil, keyUp) != nil ||
						browserRFBFixtureExchange(peer, nil, pointer) != nil {
						peerDone <- errBrowserNode
						return
					}
					var extra [1]byte
					if n, err := peer.Read(extra[:]); n != 0 || err != io.EOF {
						peerDone <- errBrowserNode
						return
					}
					peerDone <- nil
				}()
				return back, nil
			}
			reset := func(resetCtx context.Context, got browserViewTarget) error {
				if got != target || resetCalls.Add(1) != 1 {
					return errBrowserNode
				}
				close(resetStarted)
				select {
				case <-resetRelease:
					if resetOK {
						return nil
					}
				case <-resetCtx.Done():
				}
				return errBrowserNode
			}
			var handler http.Handler
			returned := make(chan struct{}, 16)
			server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				handler.ServeHTTP(w, r)
				returned <- struct{}{}
			}))
			origin := "https://" + server.Listener.Addr().String()
			handler, err = newBrowserControlWebSocketHandler(ctx, origin, gate, backend, reset)
			if err != nil {
				server.Close()
				t.Fatal(err)
			}
			server.TLS = &tls.Config{MinVersion: tls.VersionTLS13}
			server.StartTLS()
			defer server.Close()
			if _, err := newBrowserControlWebSocketHandler(ctx, origin, gate, backend, nil); err == nil {
				t.Fatal("control handler accepted missing reset")
			}
			dial := func(token string) (*websocket.Conn, *http.Response, error) {
				header := http.Header{"Origin": {origin}, "Cookie": {browserViewCookie + "=" + token}}
				return websocket.Dial(ctx, "wss"+strings.TrimPrefix(server.URL, "https")+browserControlWSPath,
					&websocket.DialOptions{HTTPClient: server.Client(), HTTPHeader: header, Subprotocols: []string{"binary"}})
			}
			waitReturned := func() {
				t.Helper()
				select {
				case <-returned:
				case <-ctx.Done():
					t.Fatal("handler did not finish")
				}
			}
			deny := func(token string) {
				t.Helper()
				ws, response, err := dial(token)
				if ws != nil {
					ws.CloseNow()
				}
				if err == nil || response == nil || response.StatusCode != http.StatusForbidden {
					t.Fatal("unauthorized controller admitted", err)
				}
				waitReturned()
			}
			deny(one)
			approved.Store(true)
			deny(other)
			if backendCalls.Load() != 0 || resetCalls.Load() != 0 {
				t.Fatal("denied control allocated backend")
			}
			ws, _, err := dial(one)
			if err != nil {
				t.Fatal("approved control upgrade failed", err)
			}
			defer ws.CloseNow()
			client := websocket.NetConn(ctx, ws, websocket.MessageBinary)
			_ = client.SetDeadline(time.Now().Add(10 * time.Second))
			if browserRFBFixtureExchange(client, nil, []byte(browserRFBVersion)) != nil ||
				browserRFBFixtureExchange(client, []byte(browserRFBVersion), []byte{1, 1}) != nil ||
				browserRFBFixtureExchange(client, []byte{1}, []byte{0, 0, 0, 0}) != nil ||
				browserRFBFixtureExchange(client, []byte{1}, browserRFBFixtureInit()) != nil {
				t.Fatal("control RFB handshake failed")
			}
			deny(two)
			for _, msg := range [][]byte{keyDown, keyUp, pointer} {
				if browserRFBWrite(client, msg) != nil {
					t.Fatal("approved input failed")
				}
			}
			// Clipboard is still prohibited even in manual control mode.
			if browserRFBWrite(client, []byte{6}) != nil {
				t.Fatal("test clipboard request failed")
			}
			var extra [1]byte
			if n, err := client.Read(extra[:]); n != 0 || err == nil {
				t.Fatal("prohibited input did not close connection")
			}
			select {
			case err := <-peerDone:
				if err != nil {
					t.Fatal("approved input missing or forbidden input leaked")
				}
			case <-ctx.Done():
				t.Fatal("backend did not drain")
			}
			select {
			case <-resetStarted:
			case <-ctx.Done():
				t.Fatal("reset did not start")
			}
			// The transport drained, but pointer is still pressed in the
			// synthetic peer. No new owner before reset confirmation.
			deny(two)
			close(resetRelease)
			waitReturned()
			if backendCalls.Load() != 1 || resetCalls.Load() != 1 {
				t.Fatal("unexpected backend or reset calls")
			}
			next, err := gate.open(ctx, two)
			if !resetOK {
				if err == nil || next != nil {
					t.Fatal("failed reset allowed old runtime access")
				}
				return
			}
			if err != nil || gate.acquireControl(ctx, next) != nil {
				t.Fatal("confirmed reset did not release exclusive slot")
			}
			gate.revoke(next)
			_ = gate.finishDrained(next)
		})
	}
}
