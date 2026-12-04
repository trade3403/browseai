package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net"
	"testing"
	"time"
)

func TestBrowserRFBRequests(t *testing.T) {
	pixel := []byte{0, 0, 0, 0, 32, 24, 0, 1, 0, 255, 0, 255, 0, 255, 0, 8, 16, 0, 0, 0}
	update := []byte{3, 1, 0, 0, 0, 0, 0, 20, 0, 10}
	for _, msg := range [][]byte{pixel, update} {
		got, err := browserRFBReadRequest(bytes.NewReader(msg))
		if err != nil || !bytes.Equal(got, msg) {
			t.Fatal("valid display request rejected", err)
		}
	}
	enc := []byte{2, 0, 0, 2, 0, 0, 0, 7, 255, 255, 255, 17}
	got, err := browserRFBReadRequest(bytes.NewReader(enc))
	if err != nil || !bytes.Equal(got, []byte{2, 0, 0, 1, 0, 0, 0, 0}) {
		t.Fatal("extensions not stripped", err)
	}
	badPixel := append([]byte(nil), pixel...)
	badPixel[14] = 30
	badUpdate := append([]byte(nil), update...)
	badUpdate[1] = 2
	for _, msg := range [][]byte{
		{4, 1, 0, 0, 0, 0, 0, 65},
		{5, 1, 0, 1, 0, 1},
		{6, 0, 0, 0, 0, 0, 0, 1, 65},
		{150}, {251}, {255},
		{2, 0, 0, 65}, {2, 0, 0, 1}, {0}, {3, 0},
		badPixel, badUpdate, {3, 0, 0, 0, 0, 0, 0, 0, 0, 1},
	} {
		if got, err := browserRFBReadRequest(bytes.NewReader(msg)); err == nil || got != nil {
			t.Fatalf("unsafe request accepted: type=%d", msg[0])
		}
	}
}

func browserRFBFixtureExchange(r io.ReadWriter, write, want []byte) error {
	if browserRFBWrite(r, write) != nil {
		return errBrowserNode
	}
	got := make([]byte, len(want))
	if _, err := io.ReadFull(r, got); err != nil || !bytes.Equal(got, want) {
		return errBrowserNode
	}
	return nil
}

func browserRFBFixtureInit() []byte {
	init := make([]byte, 28)
	binary.BigEndian.PutUint16(init[:2], 20)
	binary.BigEndian.PutUint16(init[2:4], 10)
	copy(init[4:], []byte{32, 24, 0, 1, 0, 255, 0, 255, 0, 255, 0, 8, 16, 0, 0, 0})
	binary.BigEndian.PutUint32(init[20:24], 4)
	copy(init[24:], "test")
	return init
}

// This is a synthetic protocol peer, not an X11 or VNC server.
func TestBrowserRFBRelayReadOnly(t *testing.T) {
	for _, mode := range []string{"keyboard", "pointer", "clipboard", "logout", "stop"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer cancel()
			sessions, target, token, _, _ := browserViewFixture(t)
			gate, err := newBrowserViewGate(target, sessions, func(context.Context, principal, browserViewTarget, bool) error { return nil })
			if err != nil {
				t.Fatal(err)
			}
			client, front := net.Pipe()
			defer client.Close()
			back, server := net.Pipe()
			defer server.Close()
			deadline := time.Now().Add(6 * time.Second)
			_ = client.SetDeadline(deadline)
			_ = server.SetDeadline(deadline)
			result := make(chan error, 1)
			go func() { result <- relayBrowserRFB(ctx, gate, token, front, back) }()
			defer func() {
				cancel()
				_ = client.Close()
				_ = server.Close()
				<-result
			}()
			peer := make(chan error, 1)
			request := []byte{3, 0, 0, 0, 0, 0, 0, 1, 0, 1}
			// A raw, single-pixel framebuffer update.
			frame := []byte{0, 0, 0, 1, 0, 0, 0, 0, 0, 1, 0, 1, 0, 0, 0, 0, 255, 0, 0, 0}
			go func() {
				if browserRFBFixtureExchange(server, []byte(browserRFBVersion), []byte(browserRFBVersion)) != nil ||
					browserRFBFixtureExchange(server, []byte{1, 1}, []byte{1}) != nil ||
					browserRFBFixtureExchange(server, []byte{0, 0, 0, 0}, []byte{1}) != nil ||
					browserRFBFixtureExchange(server, browserRFBFixtureInit(), request) != nil ||
					browserRFBWrite(server, frame) != nil {
					peer <- errBrowserNode
					return
				}
				var denied [1]byte
				n, err := server.Read(denied[:])
				if n != 0 || err != io.EOF {
					peer <- errBrowserNode
					return
				}
				peer <- nil
			}()
			if browserRFBFixtureExchange(client, nil, []byte(browserRFBVersion)) != nil ||
				browserRFBFixtureExchange(client, []byte(browserRFBVersion), []byte{1, 1}) != nil ||
				browserRFBFixtureExchange(client, []byte{1}, []byte{0, 0, 0, 0}) != nil ||
				browserRFBFixtureExchange(client, []byte{1}, browserRFBFixtureInit()) != nil ||
				browserRFBFixtureExchange(client, request, frame) != nil {
				t.Fatal("RFB handshake or framebuffer relay failed")
			}
			switch mode {
			case "keyboard", "pointer", "clipboard":
				kind := map[string]byte{"keyboard": 4, "pointer": 5, "clipboard": 6}[mode]
				if browserRFBWrite(client, []byte{kind}) != nil {
					t.Fatal("test request failed")
				}
			case "logout":
				if (sessionService{store: sessions}).logout(ctx, token) != nil {
					t.Fatal("logout failed")
				}
			case "stop":
				gate.stop()
			}
			if err := <-peer; err != nil {
				t.Fatal("denied request leaked or idle transport did not close", err)
			}
			var extra [1]byte
			if n, err := client.Read(extra[:]); n != 0 || err != io.EOF {
				t.Fatal("revoked client remained connected", err)
			}
		})
	}
}

func TestBrowserRFBHandshakeRejectsUnexpectedVersion(t *testing.T) {
	for _, version := range []string{"RFB 003.003\n", "RFB 003.007\n", "not RFB data"} {
		client, backend := &bytes.Buffer{}, bytes.NewBufferString(version)
		if browserRFBHandshake(client, backend) == nil || client.Len() != 0 {
			t.Fatal("unexpected RFB version accepted")
		}
	}
}
