package device

import (
	"encoding/json"
	"net"
	"slices"
	"testing"
	"time"

	"github.com/gouthamve/interstate75/client"
	"github.com/gouthamve/interstate75/server/proto"
)

// panel is a stand-in for a board: it speaks the client's side of the protocol.
type panel struct {
	t    *testing.T
	conn net.Conn
	fb   []uint16
}

func connect(t *testing.T, addr string, hello proto.Hello) *panel {
	t.Helper()
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	body, _ := json.Marshal(hello)
	if err := proto.WriteMsg(conn, proto.Header{Type: proto.MsgHello}, body); err != nil {
		t.Fatal(err)
	}
	return &panel{t, conn, make([]uint16, hello.W*hello.H)}
}

// frame reads one frame, applies it and acknowledges it.
func (p *panel) frame() proto.Header {
	p.t.Helper()
	p.conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	h, payload, err := proto.ReadMsg(p.conn, uint32(len(p.fb)*2))
	if err != nil {
		p.t.Fatal(err)
	}
	if err := proto.Decode(h, payload, p.fb); err != nil {
		p.t.Fatal(err)
	}
	if err := proto.WriteMsg(p.conn, proto.Header{Type: proto.MsgAck}, nil); err != nil {
		p.t.Fatal(err)
	}
	return h
}

func start(t *testing.T, update bool) (*Manager, string) {
	t.Helper()
	m, err := NewManager(t.TempDir(), 50, update)
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go m.Serve(l)
	return m, l.Addr().String()
}

func TestStream(t *testing.T) {
	m, addr := start(t, false)
	p := connect(t, addr, proto.Hello{ID: "aabbcc", W: 64, H: 32})

	if h := p.frame(); h.Type == proto.MsgDelta {
		t.Fatal("first frame was a delta")
	}
	d := m.Get("aabbcc")
	if d == nil {
		t.Fatal("panel not registered")
	}
	if cfg := d.Config(); cfg.W != 64 || cfg.H != 32 || cfg.Virtual {
		t.Fatalf("config %+v", cfg)
	}

	// A solid colour arrives exactly, at the chosen brightness.
	if err := d.Update(map[string]any{"effect": "color", "color": "#ff8000", "brightness": 40.0}); err != nil {
		t.Fatal(err)
	}
	want := make([]uint16, 64*32)
	for i := range want {
		want[i] = 0xFC00 // #ff8000 as RGB565
	}
	deadline := time.Now().Add(3 * time.Second)
	var h proto.Header
	for !slices.Equal(p.fb, want) || h.A != 102 {
		if time.Now().After(deadline) {
			t.Fatalf("colour never arrived; brightness byte %d", h.A)
		}
		h = p.frame()
	}

	// A picture that does not change is confirmed about once a second with
	// empty frames, not resent.
	begin := time.Now()
	h = p.frame()
	if h.Type != proto.MsgDelta || h.Len != 0 {
		t.Errorf("unchanged picture sent as type %#x, %d bytes", h.Type, h.Len)
	}
	if wait := time.Since(begin); wait < 300*time.Millisecond || wait > 2*time.Second {
		t.Errorf("keepalive after %v", wait)
	}

	// A brightness change repaints the panel even though no pixel differs.
	d.Update(map[string]any{"brightness": 100.0})
	if h = p.frame(); h.Type == proto.MsgDelta || h.A != 255 {
		t.Errorf("after brightness change: type %#x brightness %d", h.Type, h.A)
	}

	if err := d.Update(map[string]any{"effect": "nope"}); err == nil {
		t.Error("unknown effect accepted")
	}
	if err := d.Update(map[string]any{"speed": 2.0, "color": "red"}); err == nil || d.Config().State.Speed != 1 {
		t.Error("a bad value did not leave the settings alone")
	}
}

// A panel that stops acknowledging is not sent an ever-growing backlog.
func TestBackpressure(t *testing.T) {
	m, addr := start(t, false)
	p := connect(t, addr, proto.Hello{ID: "slow", W: 64, H: 64})
	p.frame()
	m.Get("slow").Update(map[string]any{"effect": "bench"})

	time.Sleep(500 * time.Millisecond) // 25 frames drawn, none acknowledged
	got := 0
	for {
		p.conn.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
		if _, _, err := proto.ReadMsg(p.conn, 1<<20); err != nil {
			break
		}
		got++
	}
	if got > window {
		t.Errorf("%d frames sent without acknowledgement, window is %d", got, window)
	}
}

func TestReconnectReplaces(t *testing.T) {
	m, addr := start(t, false)
	first := connect(t, addr, proto.Hello{ID: "p1", W: 32, H: 32})
	first.frame()
	second := connect(t, addr, proto.Hello{ID: "p1", W: 64, H: 64})
	if h := second.frame(); h.Type == proto.MsgDelta {
		t.Error("new connection started with a delta")
	}
	if cfg := m.Get("p1").Config(); cfg.W != 64 || cfg.H != 64 {
		t.Errorf("size not updated: %+v", cfg)
	}
	first.conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	for {
		if _, _, err := proto.ReadMsg(first.conn, 1<<20); err != nil {
			break // closed by the server
		}
	}
	if len(m.List()) != 1 {
		t.Errorf("%d panels, want 1", len(m.List()))
	}
}

func TestUpdatePush(t *testing.T) {
	m, addr := start(t, true)
	p := connect(t, addr, proto.Hello{ID: "old", W: 64, H: 64, FW: "stale"})
	var names []string
	for {
		p.conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		h, payload, err := proto.ReadMsg(p.conn, 1<<20)
		if err != nil {
			t.Fatal(err)
		}
		if h.Type == proto.MsgReboot {
			break
		}
		if h.Type != proto.MsgFile {
			t.Fatalf("unexpected message type %#x", h.Type)
		}
		name, body := string(payload[:h.A]), payload[h.A:]
		names = append(names, name)
		if name == "version.py" {
			if string(body) != "VERSION = \""+client.Version+"\"\n" {
				t.Errorf("version.py: %q", body)
			}
		} else if string(body) != string(client.File(name)) {
			t.Errorf("%s: contents differ", name)
		}
	}
	if want := append(slices.Clone(client.Names), "version.py"); !slices.Equal(names, want) {
		t.Errorf("files %v, want %v", names, want)
	}
	p.conn.Close()
	if m.Get("old") != nil {
		t.Error("a board being updated was registered")
	}

	// It comes back still reporting the old version: stream to it rather
	// than update it in a loop.
	again := connect(t, addr, proto.Hello{ID: "old", W: 64, H: 64, FW: "stale"})
	if h := again.frame(); h.Type == proto.MsgFile {
		t.Error("update sent twice")
	}
	// A current board is left alone.
	current := connect(t, addr, proto.Hello{ID: "new", W: 64, H: 64, FW: client.Version})
	current.frame()
}

func TestSettingsPersist(t *testing.T) {
	dir := t.TempDir()
	m, err := NewManager(dir, 20, false)
	if err != nil {
		t.Fatal(err)
	}
	d, err := m.AddVirtual("Desk", 128, 128)
	if err != nil {
		t.Fatal(err)
	}
	d.Update(map[string]any{"effect": "rain", "speed": 2.5})
	if err := m.Save(); err != nil {
		t.Fatal(err)
	}
	again, err := NewManager(dir, 20, false)
	if err != nil {
		t.Fatal(err)
	}
	cfg := again.Get(d.ID()).Config()
	if cfg.Name != "Desk" || cfg.W != 128 || !cfg.Virtual || cfg.State.Effect != "rain" || cfg.State.Speed != 2.5 {
		t.Errorf("reloaded %+v", cfg)
	}
	if _, err := m.AddVirtual("Huge", 4096, 4096); err == nil {
		t.Error("oversized panel accepted")
	}
}
