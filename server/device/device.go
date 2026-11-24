package device

import (
	"fmt"
	"log"
	"net"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gouthamve/interstate75/server/apps"
	"github.com/gouthamve/interstate75/server/canvas"
	"github.com/gouthamve/interstate75/server/config"
	"github.com/gouthamve/interstate75/server/director"
	"github.com/gouthamve/interstate75/server/proto"
)

const (
	// Frames sent but not yet acknowledged. Two lets the next frame travel
	// while the panel is busy showing the last one.
	window       = 2
	keepalive    = time.Second // an unchanged picture is still confirmed this often
	writeTimeout = 3 * time.Second
)

// State is what the control page can change.
type State struct {
	// Pin is the screen or rotation to show whatever the schedule says;
	// "" follows the schedule.
	Pin        string  `json:"pin"`
	Speed      float64 `json:"speed"`
	Brightness int     `json:"brightness"` // unless the schedule sets one
	Color      string  `json:"color"`      // for screens without a colour of their own

	// Effect is what Pin was called before there were schedules.
	Effect string `json:"effect,omitempty"`
}

var defaultState = State{Pin: "fire", Speed: 1, Brightness: 50, Color: "#ff7a18"}

// Live is what every panel draws from: the config file as last read, and
// Home Assistant if it is set up.
type Live struct {
	Config *config.Config
	Hass   apps.Sources
}

// Config is what is remembered about a panel between runs.
type Config struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	W       int    `json:"width"`
	H       int    `json:"height"`
	Virtual bool   `json:"virtual"` // exists only as a preview in the browser
	State   State  `json:"state"`
}

// Stats describe the last full second of a connected panel.
type Stats struct {
	Connected bool    `json:"connected"`
	FPS       float64 `json:"fps"`  // frames the panel confirmed showing
	Kbps      float64 `json:"kbps"` // kilobits sent
}

type event struct {
	kind   int
	conn   net.Conn
	screen string
	notice director.Notice
}

const (
	evAttach = iota
	evDetach
	evAck
	evKick   // close the connection so the board reconnects
	evReload // a screen's files changed
	evNotify
)

// Device renders one panel's picture and sends it to the panel when one is
// connected. All drawing and sending happens on its run goroutine.
type Device struct {
	id   string
	dir  string // the data directory
	fps  int
	live *atomic.Pointer[Live]

	mu      sync.Mutex
	cfg     Config
	showing director.Info
	stats   Stats
	board   proto.Hello // what the connected board last said about itself
	subs    map[chan []byte]struct{}

	events chan event
	quit   chan struct{}
}

func newDevice(cfg Config, dataDir string, fps int, live *atomic.Pointer[Live]) *Device {
	d := &Device{
		id:     cfg.ID,
		dir:    dataDir,
		fps:    fps,
		live:   live,
		cfg:    cfg,
		subs:   map[chan []byte]struct{}{},
		events: make(chan event, 16),
		quit:   make(chan struct{}),
	}
	go d.run()
	return d
}

func (d *Device) ID() string { return d.id }

// Showing reports what the panel last drew, and why.
func (d *Device) Showing() director.Info {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.showing
}

func (d *Device) Config() Config {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.cfg
}

func (d *Device) Stats() Stats {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.stats
}

// Update applies a partial change, given as decoded JSON. Nothing changes if
// any value is bad.
func (d *Device) Update(changes map[string]any) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	cfg := d.cfg
	for key, value := range changes {
		number, isNumber := value.(float64)
		text, isText := value.(string)
		switch {
		case key == "pin" && isText && (text == "" || d.live.Load().Config.Has(text)):
			cfg.State.Pin = text
		case key == "speed" && isNumber:
			cfg.State.Speed = min(3, max(0.1, number))
		case key == "brightness" && isNumber:
			cfg.State.Brightness = int(min(100, max(0, number)))
		case key == "color" && isText && validColour(text):
			cfg.State.Color = text
		case key == "name" && isText && text != "" && len(text) <= 40:
			cfg.Name = text
		default:
			return fmt.Errorf("bad value for %s", key)
		}
	}
	d.cfg = cfg
	return nil
}

func validColour(s string) bool {
	_, err := apps.ParseColour(s)
	return err == nil
}

// Notify shows a message on the panel for a while.
func (d *Device) Notify(n director.Notice) { d.send(event{kind: evNotify, notice: n}) }

// greet records what a board reported when it connected, its panel size
// above all.
func (d *Device) greet(hello proto.Hello) {
	d.mu.Lock()
	d.board = hello
	if d.cfg.W != hello.W || d.cfg.H != hello.H {
		d.cfg.W, d.cfg.H = hello.W, hello.H
	}
	d.mu.Unlock()
}

// kickIfStale disconnects a board that does not run version, so that it
// reconnects and is offered the update.
func (d *Device) kickIfStale(version string) {
	d.mu.Lock()
	stale := d.stats.Connected && d.board.FW != version
	d.mu.Unlock()
	if stale {
		d.send(event{kind: evKick})
	}
}

// Subscribe returns a stream of preview frames: width and height (u16
// little-endian each), then three bytes (R, G, B) per pixel. Frames are
// dropped if the reader falls behind.
func (d *Device) Subscribe() (frames <-chan []byte, cancel func()) {
	ch := make(chan []byte, 1)
	d.mu.Lock()
	d.subs[ch] = struct{}{}
	d.mu.Unlock()
	return ch, func() {
		d.mu.Lock()
		delete(d.subs, ch)
		d.mu.Unlock()
	}
}

func (d *Device) publish(f *canvas.Frame) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.subs) == 0 {
		return
	}
	msg := make([]byte, 4, 4+len(f.Pix)*3)
	msg[0], msg[1] = byte(f.W), byte(f.W>>8)
	msg[2], msg[3] = byte(f.H), byte(f.H>>8)
	for _, c := range f.Pix {
		msg = append(msg, byte(c>>16), byte(c>>8), byte(c))
	}
	for ch := range d.subs {
		select {
		case ch <- msg:
		default:
		}
	}
}

func (d *Device) send(ev event) {
	select {
	case d.events <- ev:
	case <-d.quit:
	}
}

func (d *Device) stop() { close(d.quit) }

// link is the state of the connection to a panel; only run touches it.
type link struct {
	conn      net.Conn
	inflight  int
	shown     []uint16 // the last frame sent, nil if the next must be whole
	scale     uint8    // brightness that frame was sent with
	lastSend  time.Time
	acked     int
	sentBytes int
	kinds     [3]int // raw, delta, palette frames sent
}

func (d *Device) run() {
	ticker := time.NewTicker(time.Second / time.Duration(d.fps))
	defer ticker.Stop()

	var (
		l          link
		show       = director.New()
		frame      *canvas.Frame
		cur        []uint16
		dirty      bool // cur has not been offered to the panel yet
		brightness int
		last       = time.Now()
		statsAt    = time.Now()
		logAt      = time.Now()
	)

	drop := func(why string) {
		if l.conn != nil {
			log.Printf("%s: disconnected: %s", d.id, why)
			l.conn.Close()
			l = link{}
		}
	}

	trySend := func() {
		if l.conn == nil || !dirty || l.inflight >= window {
			return
		}
		scale := uint8(brightness * 255 / 100)
		prev := l.shown
		if scale != l.scale {
			prev = nil // a brightness change repaints every pixel
		}
		dirty = false
		if prev != nil && slices.Equal(prev, cur) && time.Since(l.lastSend) < keepalive {
			return
		}
		typ, b, payload := proto.Encode(prev, cur)
		l.conn.SetWriteDeadline(time.Now().Add(writeTimeout))
		if err := proto.WriteMsg(l.conn, proto.Header{Type: typ, A: scale, B: b}, payload); err != nil {
			drop(err.Error())
			return
		}
		l.shown = append(l.shown[:0], cur...)
		l.scale = scale
		l.inflight++
		l.lastSend = time.Now()
		l.sentBytes += proto.HeaderSize + len(payload)
		l.kinds[typ-proto.MsgRaw]++
	}

	for {
		select {
		case <-d.quit:
			drop("removed")
			return

		case ev := <-d.events:
			switch ev.kind {
			case evAttach:
				drop("replaced by a new connection")
				l = link{conn: ev.conn}
				// The board may have a different panel than last time, so
				// its first frame is the next one drawn, not the current one.
				dirty = false
				statsAt, logAt = time.Now(), time.Now()
				log.Printf("%s: connected from %s", d.id, ev.conn.RemoteAddr())
			case evDetach:
				if ev.conn == l.conn {
					drop("connection lost")
				} else {
					ev.conn.Close()
				}
			case evKick:
				drop("new firmware available")
			case evReload:
				show.Reload(ev.screen)
			case evNotify:
				show.Notify(ev.notice)
			case evAck:
				if ev.conn == l.conn && l.inflight > 0 {
					l.inflight--
					l.acked++
					trySend()
				}
			}

		case now := <-ticker.C:
			cfg, live := d.Config(), d.live.Load()
			if frame == nil || frame.W != cfg.W || frame.H != cfg.H {
				frame = canvas.New(cfg.W, cfg.H)
				l.shown = nil
			}
			// Capped so that time spent loading a screen's files is not
			// animated through in one jump.
			dt := min(time.Since(last).Seconds(), 0.25)
			last = time.Now()
			colour, _ := apps.ParseColour(cfg.State.Color)
			info := show.Draw(director.Input{
				Now: now, Dt: dt * cfg.State.Speed,
				Config: live.Config, Hass: live.Hass,
				Dir: d.dir, Panel: d.id, Pin: cfg.State.Pin, Accent: colour,
			}, frame)
			brightness = cfg.State.Brightness
			if info.Brightness >= 0 {
				brightness = info.Brightness
			}
			d.mu.Lock()
			d.showing = info
			d.mu.Unlock()
			cur = frame.Pack565(cur)
			dirty = true
			d.publish(frame)
			trySend()

			if span := now.Sub(statsAt); span >= time.Second {
				stats := Stats{Connected: l.conn != nil}
				if l.conn != nil {
					stats.FPS = float64(l.acked) / span.Seconds()
					stats.Kbps = float64(l.sentBytes) * 8 / 1000 / span.Seconds()
				}
				d.mu.Lock()
				d.stats = stats
				d.mu.Unlock()
				if l.conn != nil && now.Sub(logAt) >= 10*time.Second {
					log.Printf("%s: %s %.1f fps, %.0f kbit/s, frames raw/delta/palette %d/%d/%d",
						d.id, info.Screen, stats.FPS, stats.Kbps, l.kinds[0], l.kinds[1], l.kinds[2])
					logAt = now
					l.kinds = [3]int{}
				}
				l.acked, l.sentBytes = 0, 0
				statsAt = now
			}
		}
	}
}
