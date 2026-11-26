package device

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"

	"github.com/gouthamve/interstate75/server/proto"
)

// panel is a stand-in for a board: it speaks the board's side of the protocol.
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
	m, err := NewManager(Options{Dir: t.TempDir(), FPS: 50, Update: update})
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
	if err := d.Update(map[string]any{"pin": "color", "color": "#ff8000", "brightness": 40.0}); err != nil {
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

	if err := d.Update(map[string]any{"pin": "nope"}); err == nil {
		t.Error("a pin that names nothing was accepted")
	}
	if info := d.Showing(); info.Screen != "color" || info.Why != "pinned" {
		t.Errorf("showing %+v", info)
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
	m.Get("slow").Update(map[string]any{"pin": "bench"})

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

func TestSettingsPersist(t *testing.T) {
	dir := t.TempDir()
	m, err := NewManager(Options{Dir: dir, FPS: 20})
	if err != nil {
		t.Fatal(err)
	}
	d, err := m.AddVirtual("Desk", 128, 128)
	if err != nil {
		t.Fatal(err)
	}
	d.Update(map[string]any{"pin": "rain", "speed": 2.5})
	if err := m.Save(); err != nil {
		t.Fatal(err)
	}
	again, err := NewManager(Options{Dir: dir, FPS: 20})
	if err != nil {
		t.Fatal(err)
	}
	cfg := again.Get(d.ID()).Config()
	if cfg.Name != "Desk" || cfg.W != 128 || !cfg.Virtual || cfg.State.Pin != "rain" || cfg.State.Speed != 2.5 {
		t.Errorf("reloaded %+v", cfg)
	}
	if _, err := m.AddVirtual("Huge", 4096, 4096); err == nil {
		t.Error("oversized panel accepted")
	}
}

func TestFirmwarePush(t *testing.T) {
	m, addr := start(t, true)
	path := filepath.Join(t.TempDir(), "i75.bin")
	image := func(version string) []byte {
		return []byte("code\x00" + versionMarker + version + "\x00more code")
	}
	if err := os.WriteFile(path, image("v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	m.WatchFirmware(path)

	// A board on other firmware is sent the image and nothing else.
	p := connect(t, addr, proto.Hello{ID: "fw", W: 64, H: 64, FW: "v0"})
	p.conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	h, payload, err := proto.ReadMsg(p.conn, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if h.Type != proto.MsgFirmware || string(payload) != string(image("v1")) {
		t.Fatalf("got message type %#x with %d bytes", h.Type, len(payload))
	}
	p.conn.Close()
	if m.Get("fw") != nil {
		t.Error("a board being updated was registered")
	}
	// It comes back still on the old version: stream to it rather than
	// update it in a loop.
	stuck := connect(t, addr, proto.Hello{ID: "fw", W: 64, H: 64, FW: "v0"})
	if h := stuck.frame(); h.Type == proto.MsgFirmware {
		t.Error("update sent twice")
	}

	// Running it, the board is streamed to.
	current := connect(t, addr, proto.Hello{ID: "fw", W: 64, H: 64, FW: "v1"})
	for began := time.Now(); time.Since(began) < 1500*time.Millisecond; {
		current.frame()
	}

	// A new file on disk: the board is disconnected so that it comes back
	// for it.
	if err := os.WriteFile(path, image("v2"), 0o644); err != nil {
		t.Fatal(err)
	}
	os.Chtimes(path, time.Now(), time.Now().Add(time.Hour))
	m.loadFirmware()
	for {
		current.conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		if _, _, err := proto.ReadMsg(current.conn, 1<<20); err != nil {
			if !errors.Is(err, io.EOF) && !errors.Is(err, syscall.ECONNRESET) {
				t.Fatalf("waiting to be disconnected: %v", err)
			}
			break
		}
		proto.WriteMsg(current.conn, proto.Header{Type: proto.MsgAck}, nil)
	}
	again := connect(t, addr, proto.Hello{ID: "fw", W: 64, H: 64, FW: "v1"})
	again.conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	if h, payload, err := proto.ReadMsg(again.conn, 1<<20); err != nil || h.Type != proto.MsgFirmware || string(payload) != string(image("v2")) {
		t.Fatalf("after a new file: type %#x, %v", h.Type, err)
	}

	if _, err := firmwareVersion([]byte("not firmware")); err == nil {
		t.Error("a file with no version was accepted")
	}
}

// The config file is read again when it changes, and a broken one is
// reported without replacing the one in use.
func TestConfigReload(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "my.yaml")
	write := func(text string, age time.Duration) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		os.Chtimes(path, time.Now(), time.Now().Add(age))
	}
	write("screens: {red: {app: color, color: \"#ff0000\"}}\npanels: {p1: {default: red}}\n", 0)
	m, err := NewManager(Options{Dir: dir, Config: path, FPS: 50})
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go m.Serve(l)
	p := connect(t, l.Addr().String(), proto.Hello{ID: "p1", W: 8, H: 8})
	p.frame()
	m.Get("p1").Update(map[string]any{"pin": ""})
	until := func(colour uint16) {
		t.Helper()
		for deadline := time.Now().Add(3 * time.Second); p.fb[0] != colour; p.frame() {
			if time.Now().After(deadline) {
				t.Fatalf("panel shows %04x, want %04x", p.fb[0], colour)
			}
		}
	}
	until(0xF800)

	write("screens: {red: {app: color, color: \"#0000ff\"}}\npanels: {p1: {default: red}}\n", time.Minute)
	m.loadConfig()
	if _, problem := m.Live(); problem != "" {
		t.Fatal(problem)
	}
	until(0x001F)

	write("screens: {red: {app: nonsense}}\n", 2*time.Minute)
	m.loadConfig()
	if live, problem := m.Live(); problem == "" || live.Config.Screens["red"].App != "color" {
		t.Errorf("after a bad file: problem %q", problem)
	}
	if _, err := NewManager(Options{Dir: t.TempDir(), Config: path, FPS: 20}); err == nil {
		t.Error("started with a config file that is wrong")
	}
}

func TestOffAndBrightness(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	write := func(text string, age time.Duration) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		os.Chtimes(path, time.Now(), time.Now().Add(age))
	}
	// Settings saved before panels could be switched off.
	old := `[{"id":"p1","name":"Old","width":8,"height":8,"state":{"pin":"","speed":1,"brightness":40,"color":"#ff0000"}}]`
	if err := os.WriteFile(filepath.Join(dir, "devices.json"), []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	const screens = "screens: {red: {app: color, color: \"#ff0000\"}}\n"
	write(screens+"panels: {p1: {default: red, schedule: [{brightness: 10}]}}\n", 0)
	m, err := NewManager(Options{Dir: dir, FPS: 50})
	if err != nil {
		t.Fatal(err)
	}
	d := m.Get("p1")
	if d == nil || d.Config().State.Off {
		t.Fatalf("old settings loaded as %+v", d)
	}
	until := func(what string, ok func() bool) {
		t.Helper()
		for deadline := time.Now().Add(3 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("%s: showing %+v at %d%%", what, d.Showing(), d.Brightness())
			}
		}
	}
	until("the schedule's brightness", func() bool { return d.Brightness() == 10 && d.Showing().Screen == "red" })

	// A brightness set by hand holds until the schedule changes.
	if err := d.Update(map[string]any{"brightness": 80.0}); err != nil {
		t.Fatal(err)
	}
	if d.Brightness() != 80 {
		t.Errorf("brightness %d straight after setting 80", d.Brightness())
	}
	time.Sleep(100 * time.Millisecond)
	if d.Brightness() != 80 {
		t.Errorf("brightness %d: the schedule took it back", d.Brightness())
	}
	write(screens+"panels: {p1: {default: red, schedule: [{brightness: 20}]}}\n", time.Second)
	m.loadConfig()
	until("the new schedule's brightness", func() bool { return d.Brightness() == 20 })

	// Off keeps the pin, and is remembered.
	if err := d.Update(map[string]any{"off": true}); err != nil {
		t.Fatal(err)
	}
	if d.Update(map[string]any{"off": "yes"}) == nil {
		t.Error("off accepted something that is not true or false")
	}
	until("off", func() bool { return d.Showing().Why == "off" && d.Showing().Screen == "off" })
	if err := m.Save(); err != nil {
		t.Fatal(err)
	}
	again, err := NewManager(Options{Dir: dir, FPS: 50})
	if err != nil {
		t.Fatal(err)
	}
	if state := again.Get("p1").Config().State; !state.Off || state.Brightness != 80 {
		t.Errorf("reloaded %+v", state)
	}
	d.Update(map[string]any{"off": false})
	until("on again", func() bool { return d.Showing().Screen == "red" })
}
