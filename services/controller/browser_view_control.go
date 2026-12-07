package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net"
	"time"
)

// Only standard RFB key and pointer events are permitted in control mode.
// All other messages still pass through the strict read-only parser. The
// screen size was authenticated by the private backend during ServerInit.
func browserRFBReadControlRequest(r io.Reader, width, height uint16) ([]byte, error) {
	if width == 0 || height == 0 || width > 4096 || height > 4096 {
		return nil, errBrowserNode
	}
	var kind [1]byte
	if _, err := io.ReadFull(r, kind[:]); err != nil {
		return nil, err
	}
	switch kind[0] {
	case 4:
		msg := make([]byte, 8)
		msg[0] = kind[0]
		if _, err := io.ReadFull(r, msg[1:]); err != nil || msg[1] > 1 ||
			msg[2] != 0 || msg[3] != 0 || binary.BigEndian.Uint32(msg[4:]) == 0 {
			return nil, errBrowserNode
		}
		return msg, nil
	case 5:
		msg := make([]byte, 6)
		msg[0] = kind[0]
		if _, err := io.ReadFull(r, msg[1:]); err != nil || msg[1]&0xe0 != 0 ||
			binary.BigEndian.Uint16(msg[2:4]) >= width || binary.BigEndian.Uint16(msg[4:6]) >= height {
			return nil, errBrowserNode
		}
		return msg, nil
	default:
		return browserRFBReadRequest(io.MultiReader(bytes.NewReader(kind[:]), r))
	}
}

func browserRFBCopyControlRequests(ctx context.Context, gate *browserViewGate, view *browserViewConnection, dst, src net.Conn, width, height uint16) error {
	for {
		msg, err := browserRFBReadControlRequest(src, width, height)
		if err != nil {
			return err
		}
		// Even a display request on this transport requires an active
		// control grant. No partial or unauthorized input is forwarded.
		if gate.validate(ctx, view, true) != nil || dst.SetWriteDeadline(time.Now().Add(3*time.Second)) != nil ||
			browserRFBWrite(dst, msg) != nil {
			return errBrowserNode
		}
	}
}

// A trusted runtime reset must confirm that the former input producer
// has stopped and no pressed keys/buttons or queued input remain. Closing
// a socket alone is NOT confirmation. A production owner can instead
// retire the runtime, but must not reuse a gate for a replacement runtime.
// This callback is not an HTTP operation and must honor cancellation.
type browserControlReset func(context.Context, browserViewTarget) error

func finishBrowserControl(gate *browserViewGate, view *browserViewConnection, reset browserControlReset) error {
	gate.revoke(view)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if reset == nil || reset(ctx, gate.target) != nil || ctx.Err() != nil {
		// Keep the revoked controller slot. A failed reset seals the
		// entire old gate, including existing viewers; no handoff.
		gate.stop()
		return errBrowserNode
	}
	if err := gate.finishDrained(view); err != nil {
		gate.stop()
		return errBrowserNode
	}
	return nil
}
