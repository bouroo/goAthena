// Package protocol encodes and decodes the Ragnarok Online client wire format
// at PACKETVER 20250604: opcode tables per role, frame length resolution, and
// the packet bodies the server roles exchange.
package protocol

import (
	"errors"
	"fmt"
)

// Frame is one decoded packet: the opcode and its body (the opcode's two bytes
// excluded).
type Frame struct {
	Opcode uint16
	Body   []byte
}

// MaxFrameSize is rAthena's ceiling for a variable-length packet
// (clif.cpp rejects anything above 32768).
const MaxFrameSize = 32768

var (
	// ErrShortFrame means the buffer holds less than a whole frame; the caller
	// reads more bytes and retries.
	ErrShortFrame = errors.New("protocol: short frame")
	// ErrUnknownOpcode means the opcode is absent from the role's table for
	// this PACKETVER and the connection must be dropped.
	ErrUnknownOpcode = errors.New("protocol: unknown opcode")
	// ErrBadLength means a frame declared a length outside rAthena's accepted
	// range.
	ErrBadLength = errors.New("protocol: bad frame length")
)

// Decoder frames a stream of client packets for one role. A zero Decoder
// rejects every opcode, so build one per connection with DecoderFor.
type Decoder struct {
	table       map[uint16]int
	toCanonical map[uint16]uint16
}

// DecoderFor returns a decoder bound to a role's inbound opcode table using
// the active Profile when configured, or the built-in PACKETVER 20250604 table.
func DecoderFor(t Table) Decoder {
	if p := activeProfile.Load(); p != nil {
		var remap map[uint16]uint16
		if t >= TableLogin && t <= TableMap {
			remap = p.inboundToCanonical[t]
		}
		return Decoder{
			table:       p.InboundTable(t),
			toCanonical: remap,
		}
	}
	return Decoder{table: Inbound(t)}
}

func (d Decoder) canonical(wire uint16) uint16 {
	if d.toCanonical != nil {
		if canon, ok := d.toCanonical[wire]; ok {
			return canon
		}
	}
	return wire
}

// Known reports whether the client may send this opcode on this role.
func (d Decoder) Known(opcode uint16) bool {
	_, ok := d.table[opcode]
	return ok
}

// FrameLength returns the whole wire length of the frame at the head of buf,
// including the 2-byte opcode, or ErrShortFrame when buf is incomplete.
func (d Decoder) FrameLength(buf []byte) (int, error) {
	if len(buf) < 2 {
		return 0, ErrShortFrame
	}
	opcode := le16(buf)
	declared, ok := d.table[opcode]
	if !ok {
		return 0, fmt.Errorf("%w: 0x%04X", ErrUnknownOpcode, opcode)
	}
	if declared >= 0 {
		return declared, nil
	}
	// Variable length: the total, opcode included, is the next uint16.
	if len(buf) < 4 {
		return 0, ErrShortFrame
	}
	n := int(le16(buf[2:]))
	if n < 4 || n > MaxFrameSize {
		return 0, fmt.Errorf("%w: declared %d", ErrBadLength, n)
	}
	return n, nil
}

// ReadFrame splits one whole frame off buf, returning it and the remaining
// bytes. For a variable-length opcode the length prefix is framing metadata,
// so Body starts after it. Zero input yields a zero Frame and nil error.
func (d Decoder) ReadFrame(buf []byte) (Frame, []byte, error) {
	if len(buf) == 0 {
		return Frame{}, buf, nil
	}
	n, err := d.FrameLength(buf)
	if err != nil {
		return Frame{}, buf, err
	}
	if len(buf) < n {
		return Frame{}, buf, ErrShortFrame
	}
	wire := le16(buf)
	bodyStart := 2
	if d.table[wire] < 0 {
		bodyStart = 4
	}
	return Frame{Opcode: d.canonical(wire), Body: buf[bodyStart:n]}, buf[n:], nil
}

// EncodeFrame returns the wire bytes for a server-to-client opcode plus body.
// Fixed-size packets must match their declared length exactly; variable-length
// packets get a length prefix.
func EncodeFrame(opcode uint16, body []byte) ([]byte, error) {
	p := activeProfile.Load()
	wire := opcode
	if p != nil {
		wire = p.OutWire(opcode)
	}
	declared, ok := p.OutLength(wire)
	if !ok {
		return nil, fmt.Errorf("%w: 0x%04X is not a server-to-client opcode", ErrUnknownOpcode, wire)
	}
	if declared >= 0 && len(body)+2 != declared {
		return nil, fmt.Errorf("protocol: opcode 0x%04X wants %d body bytes, got %d", wire, declared-2, len(body))
	}
	total := len(body) + 2
	if declared < 0 {
		total += 2
	}
	if total > MaxFrameSize {
		return nil, fmt.Errorf("%w: %d bytes", ErrBadLength, total)
	}
	out := make([]byte, total)
	putLE16(out, wire)
	if declared < 0 {
		putLE16(out[2:], uint16(total)) //nolint:gosec // bounded by MaxFrameSize
		copy(out[4:], body)
		return out, nil
	}
	copy(out[2:], body)
	return out, nil
}

// le16 reads a little-endian opcode. Callers pass buffers already proven to
// hold at least two bytes by FrameLength.
func le16(b []byte) uint16 {
	return uint16(b[0]) | uint16(b[1])<<8 //nolint:gosec // G602 is a false positive: FrameLength bounds b first
}

func putLE16(b []byte, v uint16) {
	b[0] = byte(v)      //nolint:gosec // low byte, intentional truncation
	b[1] = byte(v >> 8) //nolint:gosec // high byte, intentional truncation
}
