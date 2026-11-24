// Package proto is the wire format between the server and a panel.
//
// Every message is an 8-byte little-endian header followed by Len payload
// bytes:
//
//	type u8, a u8, b u16, len u32
//
// Frames carry RGB565 pixels at full brightness; the header's a field is the
// brightness (0-255) the panel applies while expanding them. Three encodings:
//
//	MsgRaw    one u16 per pixel
//	MsgDelta  spans of (skip u16, count u16, count pixels) over the last frame
//	MsgPal    b palette entries (u16), then one index byte per pixel
//
// The panel answers each frame with MsgAck. The board's side of this lives in
// firmware/src/decode.hpp and firmware/src/client.cpp.
package proto

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

const (
	MsgHello = 0x01 // panel -> server, JSON payload
	MsgAck   = 0x02 // panel -> server, one per frame shown
	MsgRaw   = 0x10
	MsgDelta = 0x11
	MsgPal   = 0x12
	// A firmware image. The board installs it and restarts.
	MsgFirmware = 0x22
)

const HeaderSize = 8

type Header struct {
	Type uint8
	A    uint8
	B    uint16
	Len  uint32
}

// Hello is the JSON a panel sends when it connects.
type Hello struct {
	ID string `json:"id"`
	W  int    `json:"w"`
	H  int    `json:"h"`
	FW string `json:"fw"` // the firmware version it runs
}

// WriteMsg sends the header and payload in one write.
func WriteMsg(w io.Writer, h Header, payload []byte) error {
	h.Len = uint32(len(payload))
	buf := make([]byte, HeaderSize, HeaderSize+len(payload))
	buf[0], buf[1] = h.Type, h.A
	binary.LittleEndian.PutUint16(buf[2:], h.B)
	binary.LittleEndian.PutUint32(buf[4:], h.Len)
	_, err := w.Write(append(buf, payload...))
	return err
}

// ReadMsg reads one message, refusing payloads longer than max.
func ReadMsg(r io.Reader, max uint32) (Header, []byte, error) {
	var buf [HeaderSize]byte
	if _, err := io.ReadFull(r, buf[:]); err != nil {
		return Header{}, nil, err
	}
	h := Header{
		Type: buf[0],
		A:    buf[1],
		B:    binary.LittleEndian.Uint16(buf[2:]),
		Len:  binary.LittleEndian.Uint32(buf[4:]),
	}
	if h.Len > max {
		return h, nil, fmt.Errorf("message type %#x: %d bytes, limit %d", h.Type, h.Len, max)
	}
	payload := make([]byte, h.Len)
	if _, err := io.ReadFull(r, payload); err != nil {
		return h, nil, err
	}
	return h, payload, nil
}

// Encode picks the smallest encoding of cur. prev is the frame the panel is
// showing, or nil when it must be sent whole. It returns the message type,
// the header's b field and the payload, which is never longer than a raw frame.
func Encode(prev, cur []uint16) (typ uint8, b uint16, payload []byte) {
	typ, payload = MsgRaw, nil
	best := len(cur) * 2
	if prev != nil {
		if d := encodeDelta(prev, cur, best); d != nil {
			typ, payload, best = MsgDelta, d, len(d)
		}
	}
	if p, n := encodePalette(cur, best); p != nil {
		typ, b, payload = MsgPal, uint16(n), p
	}
	if typ == MsgRaw {
		payload = make([]byte, 0, len(cur)*2)
		for _, c := range cur {
			payload = binary.LittleEndian.AppendUint16(payload, c)
		}
	}
	return typ, b, payload
}

// encodeDelta returns nil if the result would not be smaller than limit bytes.
func encodeDelta(prev, cur []uint16, limit int) []byte {
	out := make([]byte, 0, 256)
	n := len(cur)
	last := 0 // first pixel not yet covered by a span
	for i := 0; i < n; i++ {
		if cur[i] == prev[i] {
			continue
		}
		// Extend over changed pixels, absorbing gaps of up to two unchanged
		// ones: a new span header costs as much as two pixels.
		end := i + 1
		for {
			k := end
			for k < n && k-end <= 2 && cur[k] == prev[k] {
				k++
			}
			if k < n && k-end <= 2 {
				end = k + 1
				continue
			}
			break
		}
		skip := i - last
		for skip > 0xFFFF {
			out = append(out, 0xFF, 0xFF, 0, 0)
			skip -= 0xFFFF
		}
		for start := i; start < end; {
			count := min(end-start, 0xFFFF)
			out = binary.LittleEndian.AppendUint16(out, uint16(skip))
			out = binary.LittleEndian.AppendUint16(out, uint16(count))
			for _, c := range cur[start : start+count] {
				out = binary.LittleEndian.AppendUint16(out, c)
			}
			start += count
			skip = 0
		}
		if len(out) >= limit {
			return nil
		}
		last = end
		i = end - 1
	}
	return out
}

// encodePalette returns nil if the frame has more than 256 colours or the
// result would not be smaller than limit bytes.
func encodePalette(cur []uint16, limit int) ([]byte, int) {
	if len(cur)+2 >= limit {
		return nil, 0
	}
	var index [1 << 16]int16 // colour -> palette slot + 1
	colours := make([]uint16, 0, 256)
	body := make([]byte, len(cur))
	for i, c := range cur {
		slot := index[c]
		if slot == 0 {
			if len(colours) == 256 {
				return nil, 0
			}
			colours = append(colours, c)
			slot = int16(len(colours))
			index[c] = slot
		}
		body[i] = byte(slot - 1)
	}
	if len(colours)*2+len(body) >= limit {
		return nil, 0
	}
	out := make([]byte, 0, len(colours)*2+len(body))
	for _, c := range colours {
		out = binary.LittleEndian.AppendUint16(out, c)
	}
	return append(out, body...), len(colours)
}

// Decode applies a frame message to fb, as the panel does. It is the
// reference for the firmware's decoders and is used by tests and virtual panels.
func Decode(h Header, payload []byte, fb []uint16) error {
	n := len(fb)
	switch h.Type {
	case MsgRaw:
		if len(payload) != n*2 {
			return fmt.Errorf("raw frame: %d bytes for %d pixels", len(payload), n)
		}
		for i := range fb {
			fb[i] = binary.LittleEndian.Uint16(payload[i*2:])
		}
	case MsgDelta:
		if len(payload)%2 != 0 {
			return errors.New("delta frame: odd length")
		}
		words := len(payload) / 2
		word := func(i int) int { return int(binary.LittleEndian.Uint16(payload[i*2:])) }
		i, o := 0, 0
		for i+2 <= words {
			o += word(i)
			count := word(i + 1)
			i += 2
			if o+count > n || i+count > words {
				return errors.New("delta frame: span out of range")
			}
			for ; count > 0; count-- {
				fb[o] = uint16(word(i))
				i++
				o++
			}
		}
		if i != words {
			return errors.New("delta frame: trailing data")
		}
	case MsgPal:
		colours := int(h.B)
		if colours > 256 || len(payload) != colours*2+n {
			return fmt.Errorf("palette frame: %d bytes for %d colours, %d pixels", len(payload), colours, n)
		}
		for i := range fb {
			slot := int(payload[colours*2+i])
			if slot >= colours {
				return errors.New("palette frame: index out of range")
			}
			fb[i] = binary.LittleEndian.Uint16(payload[slot*2:])
		}
	default:
		return fmt.Errorf("not a frame: type %#x", h.Type)
	}
	return nil
}
