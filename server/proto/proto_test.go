package proto

import (
	"bytes"
	"encoding/hex"
	"math/rand"
	"slices"
	"testing"
)

// The same frames and bytes are in firmware/test/decode_test.cpp, which checks
// the board's decoders. Change both together.
var (
	goldenPrev = []uint16{0, 0, 0, 0, 0xF800, 0xF800, 0, 0, 0, 0, 0, 0, 0x07E0, 0, 0, 0x001F}
	goldenCur  = []uint16{0, 0xFFFF, 0, 0, 0xF800, 0x1234, 0, 0, 0, 0, 0, 0, 0x07E0, 0xABCD, 0, 0x8410}
)

const (
	goldenDelta = "01000100ffff0300010034120700030 0cdab00001084"
	goldenPal   = "0000ffff00f8341 2e007cdab1084" + "00010000020300000000000004050006"
)

func unhex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(string(bytes.ReplaceAll([]byte(s), []byte(" "), nil)))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestGolden(t *testing.T) {
	typ, _, payload := Encode(goldenPrev, goldenCur)
	if typ != MsgDelta || !bytes.Equal(payload, unhex(t, goldenDelta)) {
		t.Errorf("delta: type %#x payload %x", typ, payload)
	}
	// A palette frame only wins on bigger frames, so build this one directly.
	pal, n := encodePalette(goldenCur, 1<<20)
	if n != 7 || !bytes.Equal(pal, unhex(t, goldenPal)) {
		t.Errorf("palette: %d colours, payload %x", n, pal)
	}
	fb := make([]uint16, len(goldenCur))
	if err := Decode(Header{Type: MsgPal, B: uint16(n)}, pal, fb); err != nil || !slices.Equal(fb, goldenCur) {
		t.Errorf("palette decode: %v %v", err, fb)
	}
}

func TestRoundTrip(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	const n = 128 * 128
	noise := func() []uint16 {
		f := make([]uint16, n)
		for i := range f {
			f[i] = uint16(rng.Intn(1 << 16))
		}
		return f
	}
	few := func(colours int) []uint16 {
		f := make([]uint16, n)
		for i := range f {
			f[i] = uint16(rng.Intn(colours) * 257)
		}
		return f
	}
	sparse := func(base []uint16, changes int) []uint16 {
		f := slices.Clone(base)
		for range changes {
			f[rng.Intn(n)] ^= uint16(1 + rng.Intn(0xFFFF))
		}
		return f
	}
	base := noise()
	cases := []struct {
		name      string
		prev, cur []uint16
		want      uint8
	}{
		{"noise, no previous", nil, base, MsgRaw},
		{"noise after noise", base, noise(), MsgRaw},
		{"unchanged", base, slices.Clone(base), MsgDelta},
		{"few pixels changed", base, sparse(base, 40), MsgDelta},
		{"last pixel changed", base, append(slices.Clone(base[:n-1]), base[n-1]^1), MsgDelta},
		{"256 colours", nil, few(256), MsgPal},
		{"2 colours after noise", base, few(2), MsgPal},
		{"257 colours", nil, few(257), MsgRaw},
	}
	for _, c := range cases {
		typ, b, payload := Encode(c.prev, c.cur)
		if typ != c.want {
			t.Errorf("%s: type %#x, want %#x", c.name, typ, c.want)
		}
		if len(payload) > n*2 {
			t.Errorf("%s: %d bytes, more than a raw frame", c.name, len(payload))
		}
		fb := make([]uint16, n)
		if c.prev != nil {
			copy(fb, c.prev)
		}
		if err := Decode(Header{Type: typ, B: b}, payload, fb); err != nil {
			t.Errorf("%s: %v", c.name, err)
		} else if !slices.Equal(fb, c.cur) {
			t.Errorf("%s: decoded frame differs", c.name)
		}
	}
	if _, _, payload := Encode(base, slices.Clone(base)); len(payload) != 0 {
		t.Errorf("unchanged frame: %d bytes, want 0", len(payload))
	}
}

func TestDecodeRejectsBadSpans(t *testing.T) {
	fb := make([]uint16, 4)
	for _, bad := range []string{"05000100ffff", "00000500ffff", "000001", "0000"} {
		if err := Decode(Header{Type: MsgDelta}, unhex(t, bad), fb); err == nil {
			t.Errorf("%s: accepted", bad)
		}
	}
}

func TestMsgRoundTrip(t *testing.T) {
	var buf bytes.Buffer
	if err := WriteMsg(&buf, Header{Type: MsgPal, A: 128, B: 7}, []byte("abc")); err != nil {
		t.Fatal(err)
	}
	h, payload, err := ReadMsg(&buf, 16)
	if err != nil || h != (Header{MsgPal, 128, 7, 3}) || string(payload) != "abc" {
		t.Errorf("%+v %q %v", h, payload, err)
	}
	WriteMsg(&buf, Header{Type: MsgRaw}, make([]byte, 32))
	if _, _, err := ReadMsg(&buf, 16); err == nil {
		t.Error("oversized message accepted")
	}
}
