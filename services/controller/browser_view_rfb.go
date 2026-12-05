package main

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"time"
)

const browserRFBVersion = "RFB 003.008\n"

// Read-only RFB 3.8 transport for a preconnected, trusted private backend.
// Never dial a client-supplied address. No listener, WebSocket upgrade or
// production route is provided here. The caller transfers both connections.
// Keyboard, pointer, clipboard and extension messages are denied even if a
// user has control approval; the separate control transport is opt-in.
func relayBrowserRFB(ctx context.Context, gate *browserViewGate, token string, client, backend net.Conn) error {
	if client != nil {
		defer client.Close()
	}
	if backend != nil {
		defer backend.Close()
	}
	if client == nil || backend == nil {
		return errBrowserNode
	}
	view, err := gate.open(ctx, token)
	if err != nil {
		return errBrowserNode
	}
	defer func() {
		gate.revoke(view)
		_ = gate.finishDrained(view)
	}()
	return relayBrowserRFBAdmitted(ctx, gate, view, client, backend)
}

// The caller owns the admitted view and releases it only after this
// function returns. Both transports are closed before forwarding drains.
func relayBrowserRFBAdmitted(ctx context.Context, gate *browserViewGate, view *browserViewConnection, client, backend net.Conn) error {
	return relayBrowserRFBMode(ctx, gate, view, client, backend, false)
}

// Only the separately authorized control handler may select control mode.
// It must retain the controller slot until transport drain and input reset.
func relayBrowserRFBMode(ctx context.Context, gate *browserViewGate, view *browserViewConnection, client, backend net.Conn, control bool) error {
	defer client.Close()
	defer backend.Close()
	if gate.validate(ctx, view, control) != nil {
		return errBrowserNode
	}
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	// The watcher closes both sockets on loss of access, even while a
	// client is idle or a peer is blocked in a read or write.
	watched := make(chan struct{})
	go func() {
		defer close(watched)
		defer client.Close()
		defer backend.Close()
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-run.Done():
				return
			case <-view.closed:
				return
			case <-ticker.C:
				if gate.validate(run, view, control) != nil {
					return
				}
			}
		}
	}()
	defer func() {
		cancel()
		<-watched
	}()
	deadline := time.Now().Add(5 * time.Second)
	if client.SetDeadline(deadline) != nil || backend.SetDeadline(deadline) != nil {
		return errBrowserNode
	}
	width, height, err := browserRFBHandshakeSize(client, backend)
	if err != nil || client.SetDeadline(time.Time{}) != nil || backend.SetDeadline(time.Time{}) != nil {
		return errBrowserNode
	}
	// Backend-to-client bytes remain opaque RFB data. They are never
	// persisted, parsed as commands or logged. Client messages are framed
	// completely before forwarding, so partial denied messages cannot leak.
	done := make(chan error, 2)
	go func() {
		done <- browserRFBCopyFrames(run, gate, view, client, backend)
	}()
	go func() {
		if control {
			done <- browserRFBCopyControlRequests(run, gate, view, backend, client, width, height)
		} else {
			done <- browserRFBCopyRequests(run, gate, view, backend, client)
		}
	}()
	first := <-done
	cancel()
	_ = client.Close()
	_ = backend.Close()
	<-done
	if first != nil && first != io.EOF {
		return errBrowserNode
	}
	return nil
}

func browserRFBWrite(w io.Writer, p []byte) error {
	if len(p) == 0 {
		return nil
	}
	n, err := w.Write(p)
	if err != nil || n != len(p) {
		return errBrowserNode
	}
	return nil
}

// Only RFB 3.8, a private backend offering exactly the None security
// type, and shared sessions are allowed. Authentication is performed by
// the outer gate, not by the RFB protocol. Reject all other negotiations.
func browserRFBHandshake(client, backend io.ReadWriter) error {
	_, _, err := browserRFBHandshakeSize(client, backend)
	return err
}

func browserRFBHandshakeSize(client, backend io.ReadWriter) (uint16, uint16, error) {
	version := make([]byte, len(browserRFBVersion))
	if _, err := io.ReadFull(backend, version); err != nil || string(version) != browserRFBVersion ||
		browserRFBWrite(client, version) != nil {
		return 0, 0, errBrowserNode
	}
	if _, err := io.ReadFull(client, version); err != nil || string(version) != browserRFBVersion ||
		browserRFBWrite(backend, version) != nil {
		return 0, 0, errBrowserNode
	}
	var security [2]byte
	if _, err := io.ReadFull(backend, security[:]); err != nil || security != [2]byte{1, 1} ||
		browserRFBWrite(client, security[:]) != nil {
		return 0, 0, errBrowserNode
	}
	var choice [1]byte
	if _, err := io.ReadFull(client, choice[:]); err != nil || choice[0] != 1 ||
		browserRFBWrite(backend, choice[:]) != nil {
		return 0, 0, errBrowserNode
	}
	var result [4]byte
	if _, err := io.ReadFull(backend, result[:]); err != nil || binary.BigEndian.Uint32(result[:]) != 0 ||
		browserRFBWrite(client, result[:]) != nil {
		return 0, 0, errBrowserNode
	}
	if _, err := io.ReadFull(client, choice[:]); err != nil || choice[0] != 1 ||
		browserRFBWrite(backend, choice[:]) != nil {
		return 0, 0, errBrowserNode
	}
	var init [24]byte
	if _, err := io.ReadFull(backend, init[:]); err != nil {
		return 0, 0, errBrowserNode
	}
	width, height := binary.BigEndian.Uint16(init[:2]), binary.BigEndian.Uint16(init[2:4])
	size := binary.BigEndian.Uint32(init[20:])
	if width == 0 || height == 0 || width > 4096 || height > 4096 || size > 4096 {
		return 0, 0, errBrowserNode
	}
	name := make([]byte, int(size))
	if _, err := io.ReadFull(backend, name); err != nil ||
		browserRFBWrite(client, init[:]) != nil || browserRFBWrite(client, name) != nil {
		return 0, 0, errBrowserNode
	}
	return width, height, nil
}

// Allow only standard display requests. Force raw encoding, which avoids
// negotiating clipboard, input, resize, or other extension capabilities.
func browserRFBReadRequest(r io.Reader) ([]byte, error) {
	var kind [1]byte
	if _, err := io.ReadFull(r, kind[:]); err != nil {
		return nil, err
	}
	switch kind[0] {
	case 0, 3:
		length := 20
		if kind[0] == 3 {
			length = 10
		}
		msg := make([]byte, length)
		msg[0] = kind[0]
		if _, err := io.ReadFull(r, msg[1:]); err != nil {
			return nil, errBrowserNode
		}
		if kind[0] == 0 && !browserRFBPixelFormat(msg[4:]) {
			return nil, errBrowserNode
		}
		if kind[0] == 3 {
			x, y := uint32(binary.BigEndian.Uint16(msg[2:4])), uint32(binary.BigEndian.Uint16(msg[4:6]))
			w, h := uint32(binary.BigEndian.Uint16(msg[6:8])), uint32(binary.BigEndian.Uint16(msg[8:10]))
			if msg[1] > 1 || w == 0 || h == 0 || x+w > 4096 || y+h > 4096 {
				return nil, errBrowserNode
			}
		}
		return msg, nil
	case 2:
		var header [3]byte
		if _, err := io.ReadFull(r, header[:]); err != nil {
			return nil, errBrowserNode
		}
		count := binary.BigEndian.Uint16(header[1:])
		if count > 64 {
			return nil, errBrowserNode
		}
		var encodings [256]byte
		if _, err := io.ReadFull(r, encodings[:int(count)*4]); err != nil {
			return nil, errBrowserNode
		}
		return []byte{2, 0, 0, 1, 0, 0, 0, 0}, nil
	default:
		return nil, errBrowserNode
	}
}

// Limit pixel format negotiation to conventional 32-bit true color.
func browserRFBPixelFormat(p []byte) bool {
	if len(p) != 16 || p[0] != 32 || p[1] != 24 || p[2] > 1 || p[3] != 1 ||
		binary.BigEndian.Uint16(p[4:6]) != 255 || binary.BigEndian.Uint16(p[6:8]) != 255 ||
		binary.BigEndian.Uint16(p[8:10]) != 255 {
		return false
	}
	var seen uint8
	for _, shift := range p[10:13] {
		if shift != 0 && shift != 8 && shift != 16 {
			return false
		}
		seen |= 1 << (shift / 8)
	}
	return seen == 7
}

func browserRFBCopyRequests(ctx context.Context, gate *browserViewGate, view *browserViewConnection, dst, src net.Conn) error {
	for {
		msg, err := browserRFBReadRequest(src)
		if err != nil {
			return err
		}
		if gate.validate(ctx, view, false) != nil || dst.SetWriteDeadline(time.Now().Add(3*time.Second)) != nil ||
			browserRFBWrite(dst, msg) != nil {
			return errBrowserNode
		}
	}
}

func browserRFBCopyFrames(ctx context.Context, gate *browserViewGate, view *browserViewConnection, dst, src net.Conn) error {
	buf := make([]byte, 32*1024)
	for {
		n, err := src.Read(buf)
		if n > 0 {
			if gate.validate(ctx, view, false) != nil || dst.SetWriteDeadline(time.Now().Add(3*time.Second)) != nil ||
				browserRFBWrite(dst, buf[:n]) != nil {
				return errBrowserNode
			}
		}
		if err != nil {
			return err
		}
	}
}
