// Package director decides what a panel shows from moment to moment: the
// pinned screen or the scheduled one, each screen of a rotation in turn,
// and whatever has turned urgent in front of them.
package director

import (
	"path/filepath"
	"time"

	"github.com/gouthamve/interstate75/server/apps"
	"github.com/gouthamve/interstate75/server/canvas"
	"github.com/gouthamve/interstate75/server/config"
)

// Input is everything a frame depends on.
type Input struct {
	Now     time.Time
	Dt      float64 // seconds since the last frame, scaled by the panel's speed
	Config  *config.Config
	Hass    apps.Sources // nil without Home Assistant
	Transit apps.Planner // nil without a journey planner
	Grafana apps.Grafana // nil without Grafana
	Dir     string       // the data directory
	Panel   string       // the panel's id
	Pin     string       // screen or rotation chosen on the control page; "" follows the schedule
	Off     bool         // switched off: nothing but notices and urgent screens
	Accent  uint32       // colour chosen on the control page
}

// Info says what was drawn and why.
type Info struct {
	Screen     string   `json:"screen"`         // "" when a rotation has nothing to show
	Target     string   `json:"target"`         // the screen or rotation it came from
	Why        string   `json:"why"`            // pinned, schedule, default, off, urgent, notice or nothing
	Over       []string `json:"over,omitempty"` // urgent screens drawn on top
	Brightness int      `json:"-"`              // set by the schedule, or -1
	Entry      int      `json:"-"`              // the schedule entry that set it, or -1
}

// Notice is a message shown for a while, sent through the API.
type Notice struct {
	Text    string
	Colour  uint32
	Until   time.Time
	Overlay bool
}

type instance struct {
	app apps.App
	key string
}

// Director draws for one panel. It is not safe for concurrent use.
type Director struct {
	w, h   int
	hass   apps.Sources
	accent uint32
	now    time.Time
	live   map[string]*instance // by screen name; overlays have a "+" suffix

	target string
	index  int
	since  time.Time // when the current item's turn began
	skip   bool      // end the current item's turn at the next frame
	notice Notice
}

func New() *Director { return &Director{live: map[string]*instance{}} }

// Reload makes a screen start again, to pick up changed files.
func (d *Director) Reload(screen string) {
	delete(d.live, screen)
	delete(d.live, screen+"+")
}

// Skip moves a rotation on to its next screen with something to show,
// as though the current one's turn were over.
func (d *Director) Skip() { d.skip = true }

// Notify shows a notice, replacing any other.
func (d *Director) Notify(n Notice) { d.notice = n }

func (d *Director) instance(in Input, s *config.Screen, overlay bool) apps.App {
	name := s.ID
	if overlay {
		name += "+"
	}
	if inst := d.live[name]; inst != nil && inst.key == s.Key {
		return inst.app
	}
	app := s.New(apps.Env{
		W: d.w, H: d.h,
		Dir:     filepath.Join(in.Dir, "screens", s.ID),
		Overlay: overlay,
		Accent:  &d.accent,
		Hass:    d.hass,
		Transit: in.Transit,
		Grafana: in.Grafana,
		Now:     func() time.Time { return d.now },
	})
	d.live[name] = &instance{app, s.Key}
	return app
}

// status is the screen's status, raised to Urgent for eager screens that
// have something to show.
func (d *Director) status(in Input, s *config.Screen, overlay bool) apps.Status {
	status := apps.StatusOf(d.instance(in, s, overlay))
	if s.Eager && status == apps.Normal {
		return apps.Urgent
	}
	return status
}

// Draw fills f with the panel's picture for in.Now.
func (d *Director) Draw(in Input, f *canvas.Frame) Info {
	hass := in.Hass
	if hass == nil {
		hass = apps.NoSources{}
	}
	if f.W != d.w || f.H != d.h || hass != d.hass {
		d.w, d.h, d.hass = f.W, f.H, hass
		clear(d.live)
	}
	d.accent, d.now = in.Accent, in.Now
	cfg := in.Config
	info := Info{Brightness: -1, Entry: -1}

	// What to show: the pin, else the schedule, else the panel's default;
	// nothing at all when the panel is switched off.
	panel := cfg.Panels[in.Panel]
	if panel == nil {
		panel = &config.Panel{}
	}
	info.Target, info.Why = panel.Default, "default"
	gotShow, watch := false, panel.Watch
	for i, e := range panel.Schedule {
		if !e.Matches(in.Now) {
			continue
		}
		if len(e.Watch) > 0 {
			watch = append(watch[:len(watch):len(watch)], e.Watch...)
		}
		if e.Show != "" && !gotShow {
			info.Target, info.Why, gotShow = e.Show, "schedule", true
		}
		if e.Brightness != nil && info.Brightness < 0 {
			info.Brightness, info.Entry = *e.Brightness, i
		}
	}
	if cfg.Has(in.Pin) {
		info.Target, info.Why = in.Pin, "pinned"
	}
	if in.Off {
		info.Target, info.Why = config.Off, "off"
	}
	items := cfg.Items(info.Target)

	// Screens to keep running: the target's and the watched ones. The
	// rest are dropped, and start afresh when they are next wanted.
	var urgent []*config.Screen
	wanted := map[string]bool{}
	consider := func(name string) {
		if wanted[name] {
			return
		}
		s := cfg.Screens[name]
		wanted[name] = true
		if _, isRelevant := d.instance(in, s, false).(apps.Relevant); !isRelevant && !s.Eager {
			return
		}
		overlay := s.Urgent == config.Overlay
		if overlay {
			wanted[name+"+"] = true
		}
		if d.status(in, s, overlay) == apps.Urgent {
			urgent = append(urgent, s)
		}
	}
	for _, name := range watch {
		consider(name)
	}
	for _, item := range items {
		consider(item.Screen)
	}
	for name := range d.live {
		if !wanted[name] {
			delete(d.live, name)
		}
	}

	// Whose turn it is in the rotation.
	if info.Target != d.target {
		d.target, d.index, d.since = info.Target, 0, in.Now
	}
	if d.index >= len(items) {
		d.index, d.since = 0, in.Now
	}
	visible := func(i int) bool {
		return d.status(in, cfg.Screens[items[i].Screen], false) != apps.Hidden
	}
	current := -1
	if len(items) > 0 {
		over := len(items) > 1 && (d.skip || in.Now.Sub(d.since) >= items[d.index].For)
		if !over && visible(d.index) {
			current = d.index
		} else {
			for step := 1; step <= len(items) && current < 0; step++ {
				if i := (d.index + step) % len(items); visible(i) {
					current = i
				}
			}
			if current >= 0 {
				d.index, d.since = current, in.Now
			}
		}
	}

	d.skip = false

	// The picture: an urgent takeover, else the rotation's screen.
	var base *config.Screen
	if current >= 0 {
		base = cfg.Screens[items[current].Screen]
	}
	for _, s := range urgent {
		if s.Urgent == config.Takeover {
			base, info.Why = s, "urgent"
			break
		}
	}
	notice := d.notice.Text != "" && in.Now.Before(d.notice.Until)
	switch {
	case notice && !d.notice.Overlay:
		apps.Notice(f, d.notice.Text, d.notice.Colour)
		info.Why = "notice"
	case base != nil:
		d.instance(in, base, false).Step(in.Dt*base.Speed, f)
		info.Screen = base.ID
	default:
		f.Fill(0)
		info.Why = "nothing"
	}
	if notice && !d.notice.Overlay {
		return info
	}
	for _, s := range urgent {
		if s.Urgent == config.Overlay && s != base {
			d.instance(in, s, true).Step(in.Dt*s.Speed, f)
			info.Over = append(info.Over, s.ID)
		}
	}
	if notice {
		apps.Banner(f, d.notice.Text, d.notice.Colour, in.Now)
	}
	return info
}
