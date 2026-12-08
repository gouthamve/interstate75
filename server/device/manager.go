// Package device keeps track of panels: their settings, their render loops
// and the boards connected for them.
package device

import (
	"bytes"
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
	"sync/atomic"
	"time"

	"github.com/gouthamve/interstate75/server/config"
	"github.com/gouthamve/interstate75/server/grafana"
	"github.com/gouthamve/interstate75/server/hass"
	"github.com/gouthamve/interstate75/server/proto"
	"github.com/gouthamve/interstate75/server/transit"
)

const (
	helloTimeout = 10 * time.Second
	// A panel acknowledges every frame and is sent one at least every
	// second, so a silent connection is a dead one.
	ackTimeout = 15 * time.Second
	// A board that reconnects with old code this soon after an update did
	// not take it; sending it again would loop and wear its flash.
	updateRetry = 5 * time.Minute

	// A firmware image carries its version after this text.
	versionMarker = "I75-FIRMWARE-VERSION="
)

// firmware is the image boards should be running.
type firmware struct {
	version string
	image   []byte
}

type push struct {
	version string
	at      time.Time
}

// Options are what a Manager is started with.
type Options struct {
	Dir    string // settings and uploads
	Config string // the config file; config.yaml in Dir if empty
	FPS    int
	Update bool // send the firmware to boards running something else
}

type Manager struct {
	dir    string
	fps    int
	update bool
	live   atomic.Pointer[Live]

	configPath string
	configSeen time.Time // the file's time when last read, usable or not
	configErr  string    // why the file as it is now is not in use
	hass       *hass.Client
	hassFor    config.HomeAssistant // what hass was connected with
	transit    *transit.Planner
	grafana    *grafana.Client
	grafanaFor config.Grafana // what grafana was made with

	mu      sync.Mutex
	mqtt    string // why the broker cannot be used right now
	devices map[string]*Device
	updated map[string]push // what each board was last sent, and when
	saved   []byte

	firmwarePath string
	firmware     *firmware
	firmwareSeen time.Time // the file's time when last read, usable or not
}

// NewManager reads the config file, loads the known panels and starts
// drawing for them.
func NewManager(o Options) (*Manager, error) {
	dir, fps := o.Dir, o.FPS
	m := &Manager{dir: dir, fps: fps, update: o.Update, configPath: o.Config, transit: transit.New(), devices: map[string]*Device{}, updated: map[string]push{}}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	if m.configPath == "" {
		m.configPath = filepath.Join(dir, "config.yaml")
	}
	cfg, err := config.Load(m.configPath)
	if err != nil {
		return nil, err
	}
	if info, err := os.Stat(m.configPath); err == nil {
		m.configSeen = info.ModTime()
	}
	if err := m.use(cfg); err != nil {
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
			m.devices[cfg.ID] = newDevice(cfg, dir, fps, &m.live)
		}
	}
	m.saved = data
	go func() {
		for range time.Tick(2 * time.Second) {
			if err := m.Save(); err != nil {
				log.Print("saving settings: ", err)
			}
			m.loadFirmware()
			m.loadConfig()
		}
	}()
	return m, nil
}

// loadConfig picks up a changed config file. A file with mistakes in it is
// reported and otherwise ignored: the panels carry on with the last good one.
func (m *Manager) loadConfig() {
	m.mu.Lock()
	seen := m.configSeen
	m.mu.Unlock()
	info, err := os.Stat(m.configPath)
	if err != nil || info.ModTime().Equal(seen) {
		return
	}
	cfg, err := config.Load(m.configPath)
	problem := ""
	if err != nil {
		problem = err.Error()
		log.Print("config not loaded: ", err)
	} else if err = m.use(cfg); err != nil {
		problem = err.Error()
		log.Print("config not loaded: ", err)
	} else {
		log.Printf("config loaded from %s", m.configPath)
	}
	m.mu.Lock()
	m.configSeen, m.configErr = info.ModTime(), problem
	m.mu.Unlock()
}

// use makes cfg what the panels draw from, connecting to the Home
// Assistant it names if that is not the one already connected, and
// starting afresh with Grafana if how to run gcx has changed.
func (m *Manager) use(cfg *config.Config) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	var want config.HomeAssistant
	if cfg.HomeAssistant != nil {
		want = *cfg.HomeAssistant
	}
	if want != m.hassFor {
		var client *hass.Client
		if want.URL != "" {
			var err error
			if client, err = hass.New(want.URL, want.Token); err != nil {
				return fmt.Errorf("homeassistant: %w", err)
			}
		}
		if m.hass != nil {
			m.hass.Close()
		}
		m.hass, m.hassFor = client, want
	}
	var grafanaWant config.Grafana
	if cfg.Grafana != nil {
		grafanaWant = *cfg.Grafana
	}
	if m.grafana == nil || grafanaWant != m.grafanaFor {
		m.grafana, m.grafanaFor = grafana.New(grafanaWant.GCX, grafanaWant.Context), grafanaWant
	}
	live := &Live{Config: cfg, Transit: m.transit, Grafana: m.grafana}
	if m.hass != nil {
		live.Hass = m.hass
	}
	m.live.Store(live)
	return nil
}

// HassProblem says why Home Assistant cannot be used right now; it is ""
// when it can, and when the config file does not mention it.
func (m *Manager) HassProblem() string {
	m.mu.Lock()
	client := m.hass
	m.mu.Unlock()
	if client == nil {
		return ""
	}
	return client.Problem()
}

// MQTTProblem says why the MQTT broker cannot be used right now; it is ""
// when it can, and when the config file does not mention one.
func (m *Manager) MQTTProblem() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.mqtt
}

// SetMQTTProblem records what MQTTProblem reports.
func (m *Manager) SetMQTTProblem(problem string) {
	m.mu.Lock()
	m.mqtt = problem
	m.mu.Unlock()
}

// Live returns the config in use and, when the file has since been changed
// into something unusable, what is wrong with it.
func (m *Manager) Live() (*Live, string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.live.Load(), m.configErr
}

// ScreenDir is where a screen's uploads are kept.
func (m *Manager) ScreenDir(screen string) string {
	return filepath.Join(m.dir, "screens", screen)
}

// Reload makes a screen start again on every panel, to pick up changed
// uploads.
func (m *Manager) Reload(screen string) {
	for _, d := range m.List() {
		d.send(event{kind: evReload, screen: screen})
	}
}

// WatchFirmware makes the image at path the firmware that boards should
// run. The file is read again whenever it changes, and boards running
// something else are updated; it does not have to exist yet.
func (m *Manager) WatchFirmware(path string) {
	m.mu.Lock()
	m.firmwarePath = path
	m.mu.Unlock()
	m.loadFirmware()
}

// loadFirmware picks up a new firmware file and has connected boards
// reconnect to receive it.
func (m *Manager) loadFirmware() {
	m.mu.Lock()
	path, current, seen := m.firmwarePath, m.firmware, m.firmwareSeen
	m.mu.Unlock()
	if path == "" {
		return
	}
	info, err := os.Stat(path)
	if err != nil || info.ModTime().Equal(seen) {
		return
	}
	image, err := os.ReadFile(path)
	if err != nil {
		return
	}
	m.mu.Lock()
	m.firmwareSeen = info.ModTime()
	m.mu.Unlock()
	version, err := firmwareVersion(image)
	if err != nil {
		log.Printf("%s: %v", path, err)
		return
	}
	m.mu.Lock()
	m.firmware = &firmware{version: version, image: image}
	m.mu.Unlock()
	if current != nil && current.version == version {
		return
	}
	log.Printf("firmware %s loaded from %s", version, path)
	if m.update {
		for _, d := range m.List() {
			d.kickIfStale(version)
		}
	}
}

func firmwareVersion(image []byte) (string, error) {
	_, rest, found := bytes.Cut(image, []byte(versionMarker))
	version, _, ended := bytes.Cut(rest, []byte{0})
	if !found || !ended || len(version) == 0 || len(version) > 40 {
		return "", errors.New("not a firmware image: no version found")
	}
	return string(version), nil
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
	d := newDevice(cfg, m.dir, m.fps, &m.live)
	m.mu.Lock()
	m.devices[cfg.ID] = d
	m.mu.Unlock()
	return d, nil
}

// Remove forgets a panel. A board that is still running will be added
// again when it reconnects.
func (m *Manager) Remove(id string) {
	m.mu.Lock()
	d := m.devices[id]
	delete(m.devices, id)
	m.mu.Unlock()
	if d != nil {
		d.stop()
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

	m.mu.Lock()
	fw := m.firmware
	m.mu.Unlock()
	if m.update && fw != nil && hello.FW != fw.version && m.shouldUpdate(hello.ID, fw.version) {
		log.Printf("%s: runs %q, sending %s", hello.ID, hello.FW, fw.version)
		if err := sendFirmware(conn, fw.image); err != nil {
			log.Printf("%s: update failed: %v", hello.ID, err)
		}
		conn.Close()
		return
	}

	m.mu.Lock()
	d := m.devices[hello.ID]
	if d == nil {
		cfg := Config{ID: hello.ID, Name: fmt.Sprintf("Panel %s", hello.ID[max(0, len(hello.ID)-4):]), W: hello.W, H: hello.H, State: defaultState}
		d = newDevice(cfg, m.dir, m.fps, &m.live)
		m.devices[hello.ID] = d
		log.Printf("%s: new %dx%d panel", hello.ID, hello.W, hello.H)
	}
	m.mu.Unlock()
	d.greet(hello)
	d.send(event{kind: evAttach, conn: conn})

	for {
		conn.SetReadDeadline(time.Now().Add(ackTimeout))
		h, _, err := proto.ReadMsg(conn, 64)
		if err != nil {
			d.send(event{kind: evDetach, conn: conn})
			return
		}
		if h.Type == proto.MsgAck {
			d.send(event{kind: evAck, conn: conn})
		}
	}
}

func (m *Manager) shouldUpdate(id, version string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if last := m.updated[id]; last.version == version && time.Since(last.at) < updateRetry {
		log.Printf("%s: did not take %s; leaving it for now", id, version)
		return false
	}
	m.updated[id] = push{version, time.Now()}
	return true
}

// sendFirmware writes a firmware image to a board, which installs it and
// restarts.
func sendFirmware(conn net.Conn, image []byte) error {
	conn.SetDeadline(time.Now().Add(90 * time.Second))
	if err := proto.WriteMsg(conn, proto.Header{Type: proto.MsgFirmware}, image); err != nil {
		return err
	}
	io.Copy(io.Discard, conn) // wait for the board to hang up
	return nil
}
