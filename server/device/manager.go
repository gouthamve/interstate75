// Package device keeps track of panels: their settings, their render loops
// and the boards connected for them.
package device

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gouthamve/interstate75/client"
	"github.com/gouthamve/interstate75/server/proto"
)

const (
	helloTimeout = 10 * time.Second
	// A panel acknowledges every frame and is sent one at least every
	// second, so a silent connection is a dead one.
	ackTimeout = 15 * time.Second
	// A board that reconnects with old code this soon after an update did
	// not take it; sending it again would loop and wear its flash.
	updateRetry = 5 * time.Minute
)

type Manager struct {
	dir    string
	fps    int
	update bool // push the embedded client to boards running something else

	mu      sync.Mutex
	devices map[string]*Device
	updated map[string]time.Time // when each board was last sent the client
	saved   []byte
}

// NewManager loads the known panels from dir and starts drawing for them.
func NewManager(dir string, fps int, update bool) (*Manager, error) {
	m := &Manager{dir: dir, fps: fps, update: update, devices: map[string]*Device{}, updated: map[string]time.Time{}}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(m.path())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	var configs []Config
	if len(data) > 0 {
		if err := json.Unmarshal(data, &configs); err != nil {
			return nil, fmt.Errorf("%s: %w", m.path(), err)
		}
	}
	for _, cfg := range configs {
		if validID.MatchString(cfg.ID) && validSize(cfg.W, cfg.H) {
			// Settings edited by hand, or written by an older version.
			if !validColour(cfg.State.Color) {
				cfg.State.Color = defaultState.Color
			}
			if cfg.State.Speed < 0.1 || cfg.State.Speed > 3 {
				cfg.State.Speed = 1
			}
			cfg.State.Brightness = min(100, max(0, cfg.State.Brightness))
			m.devices[cfg.ID] = newDevice(cfg, dir, fps)
		}
	}
	m.saved = data
	go func() {
		for range time.Tick(2 * time.Second) {
			if err := m.Save(); err != nil {
				log.Print("saving settings: ", err)
			}
		}
	}()
	return m, nil
}

func (m *Manager) path() string { return filepath.Join(m.dir, "devices.json") }

// Save writes the panels' settings if they have changed.
func (m *Manager) Save() error {
	configs := []Config{}
	for _, d := range m.List() {
		configs = append(configs, d.Config())
	}
	data, err := json.MarshalIndent(configs, "", "  ")
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if string(data) == string(m.saved) {
		return nil
	}
	if err := os.WriteFile(m.path()+".tmp", data, 0o644); err != nil {
		return err
	}
	if err := os.Rename(m.path()+".tmp", m.path()); err != nil {
		return err
	}
	m.saved = data
	return nil
}

var validID = regexp.MustCompile(`^[a-z0-9]{1,32}$`)

func validSize(w, h int) bool {
	return w >= 8 && h >= 8 && w <= 512 && h <= 512 && w*h <= 256*256
}

func (m *Manager) Get(id string) *Device {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.devices[id]
}

// List returns the panels ordered by name.
func (m *Manager) List() []*Device {
	m.mu.Lock()
	list := make([]*Device, 0, len(m.devices))
	for _, d := range m.devices {
		list = append(list, d)
	}
	m.mu.Unlock()
	slices.SortFunc(list, func(a, b *Device) int {
		return strings.Compare(a.Config().Name+a.id, b.Config().Name+b.id)
	})
	return list
}

// AddVirtual creates a panel that exists only as a preview.
func (m *Manager) AddVirtual(name string, w, h int) (*Device, error) {
	if !validSize(w, h) {
		return nil, fmt.Errorf("unsupported size %dx%d", w, h)
	}
	if name == "" || len(name) > 40 {
		return nil, errors.New("bad name")
	}
	suffix := make([]byte, 4)
	rand.Read(suffix)
	cfg := Config{ID: "v" + hex.EncodeToString(suffix), Name: name, W: w, H: h, Virtual: true, State: defaultState}
	d := newDevice(cfg, m.dir, m.fps)
	m.mu.Lock()
	m.devices[cfg.ID] = d
	m.mu.Unlock()
	return d, nil
}

// Remove forgets a panel and deletes its uploads. A board that is still
// running will be added again when it reconnects.
func (m *Manager) Remove(id string) {
	m.mu.Lock()
	d := m.devices[id]
	delete(m.devices, id)
	m.mu.Unlock()
	if d != nil {
		d.stop()
		os.RemoveAll(d.dir)
	}
}

// Serve accepts boards on l until it is closed.
func (m *Manager) Serve(l net.Listener) error {
	for {
		conn, err := l.Accept()
		if err != nil {
			return err
		}
		go m.handle(conn)
	}
}

func (m *Manager) handle(conn net.Conn) {
	conn.SetReadDeadline(time.Now().Add(helloTimeout))
	h, payload, err := proto.ReadMsg(conn, 1024)
	var hello proto.Hello
	if err == nil && h.Type != proto.MsgHello {
		err = fmt.Errorf("expected hello, got message type %#x", h.Type)
	}
	if err == nil {
		err = json.Unmarshal(payload, &hello)
	}
	if err == nil && (!validID.MatchString(hello.ID) || !validSize(hello.W, hello.H)) {
		err = fmt.Errorf("bad hello %+v", hello)
	}
	if err != nil {
		log.Printf("%s: %v", conn.RemoteAddr(), err)
		conn.Close()
		return
	}

	if m.update && hello.FW != client.Version && m.shouldUpdate(hello.ID) {
		log.Printf("%s: runs client %q, sending %s", hello.ID, hello.FW, client.Version)
		if err := sendClient(conn); err != nil {
			log.Printf("%s: update failed: %v", hello.ID, err)
		}
		conn.Close()
		return
	}

	m.mu.Lock()
	d := m.devices[hello.ID]
	if d == nil {
		cfg := Config{ID: hello.ID, Name: fmt.Sprintf("Panel %s", hello.ID[max(0, len(hello.ID)-4):]), W: hello.W, H: hello.H, State: defaultState}
		d = newDevice(cfg, m.dir, m.fps)
		m.devices[hello.ID] = d
		log.Printf("%s: new %dx%d panel", hello.ID, hello.W, hello.H)
	}
	m.mu.Unlock()
	d.resize(hello.W, hello.H)
	d.send(event{evAttach, conn})

	for {
		conn.SetReadDeadline(time.Now().Add(ackTimeout))
		h, _, err := proto.ReadMsg(conn, 64)
		if err != nil {
			d.send(event{evDetach, conn})
			return
		}
		if h.Type == proto.MsgAck {
			d.send(event{evAck, conn})
		}
	}
}

func (m *Manager) shouldUpdate(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if last, ok := m.updated[id]; ok && time.Since(last) < updateRetry {
		log.Printf("%s: still runs an old client after an update; leaving it", id)
		return false
	}
	m.updated[id] = time.Now()
	return true
}

// sendClient writes the embedded client to a board and restarts it.
func sendClient(conn net.Conn) error {
	files := map[string][]byte{"version.py": fmt.Appendf(nil, "VERSION = %q\n", client.Version)}
	names := append(slices.Clone(client.Names), "version.py") // last: marks the update complete
	for _, name := range client.Names {
		files[name] = client.File(name)
	}
	conn.SetDeadline(time.Now().Add(60 * time.Second))
	for _, name := range names {
		h := proto.Header{Type: proto.MsgFile, A: uint8(len(name))}
		if err := proto.WriteMsg(conn, h, append([]byte(name), files[name]...)); err != nil {
			return err
		}
	}
	if err := proto.WriteMsg(conn, proto.Header{Type: proto.MsgReboot}, nil); err != nil {
		return err
	}
	io.Copy(io.Discard, conn) // wait for the board to hang up
	return nil
}
