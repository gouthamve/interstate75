package director

import (
	"testing"
	"time"

	"github.com/gouthamve/interstate75/server/apps"
	"github.com/gouthamve/interstate75/server/canvas"
	"github.com/gouthamve/interstate75/server/config"
)

// stub fills the frame with its colour, or as an overlay sets one pixel.
type stub struct {
	colour  uint32
	status  *apps.Status
	overlay bool
	steps   *int
}

func (s stub) Step(_ float64, f *canvas.Frame) {
	*s.steps++
	if s.overlay {
		f.Pix[0] = s.colour
		return
	}
	f.Fill(s.colour)
}

type relevant struct{ stub }

func (r relevant) Status() apps.Status { return *r.status }

type world struct {
	t      *testing.T
	cfg    *config.Config
	status map[string]*apps.Status
	made   map[string]int // instances created, by screen
	steps  map[string]*int
	d      *Director
	now    time.Time
	pin    string
	f      *canvas.Frame
}

// A Monday, 12:00.
var noon = time.Date(2026, 11, 2, 12, 0, 0, 0, time.UTC)

func newWorld(t *testing.T) *world {
	w := &world{
		t:      t,
		cfg:    &config.Config{Screens: map[string]*config.Screen{}, Rotations: map[string][]config.Item{}, Panels: map[string]*config.Panel{}},
		status: map[string]*apps.Status{}, made: map[string]int{}, steps: map[string]*int{},
		d: New(), now: noon, f: canvas.New(16, 16),
	}
	w.screen("off", 0, false)
	return w
}

// screen adds a screen drawing colour; relevant ones start Hidden.
func (w *world) screen(id string, colour uint32, isRelevant bool) *config.Screen {
	status, steps := new(apps.Status), new(int)
	w.status[id], w.steps[id] = status, steps
	s := &config.Screen{ID: id, Speed: 1, Urgent: config.Takeover, Key: id}
	s.New = func(env apps.Env) apps.App {
		w.made[id]++
		st := stub{colour, status, env.Overlay, steps}
		if isRelevant {
			return relevant{st}
		}
		return st
	}
	w.cfg.Screens[id] = s
	return s
}

func (w *world) draw() Info {
	return w.d.Draw(Input{Now: w.now, Dt: 0.05, Config: w.cfg, Panel: "p", Pin: w.pin}, w.f)
}

// after moves the clock on and checks what is then shown.
func (w *world) after(d time.Duration, screen, why string) Info {
	w.t.Helper()
	w.now = w.now.Add(d)
	info := w.draw()
	if info.Screen != screen || info.Why != why {
		w.t.Fatalf("at +%v: showing %q (%s), want %q (%s)", w.now.Sub(noon), info.Screen, info.Why, screen, why)
	}
	return info
}

func TestRotation(t *testing.T) {
	w := newWorld(t)
	w.screen("a", 1, false)
	w.screen("b", 2, true)
	w.screen("c", 3, false)
	w.cfg.Rotations["r"] = []config.Item{{Screen: "a", For: 10 * time.Second}, {Screen: "b", For: 10 * time.Second}, {Screen: "c", For: 20 * time.Second}}
	w.cfg.Panels["p"] = &config.Panel{Default: "r"}

	w.after(0, "a", "default")
	if w.f.Pix[5] != 1 {
		t.Errorf("drew %x", w.f.Pix[5])
	}
	w.after(9*time.Second, "a", "default")
	w.after(time.Second, "c", "default") // b is hidden
	w.after(19*time.Second, "c", "default")
	w.after(time.Second, "a", "default")

	*w.status["b"] = apps.Normal
	w.after(10*time.Second, "b", "default")
	w.after(5*time.Second, "b", "default")
	*w.status["b"] = apps.Hidden // gives up its turn early
	w.after(time.Second, "c", "default")
	if w.made["a"] != 1 || w.made["c"] != 1 {
		t.Errorf("screens were made again while in the rotation: %v", w.made)
	}

	// A rotation with nothing to show is dark.
	w.cfg.Rotations["quiet"] = []config.Item{{Screen: "b", For: time.Second}}
	w.pin = "quiet"
	w.after(time.Second, "", "nothing")
	if w.f.Pix[5] != 0 {
		t.Errorf("drew %x with nothing to show", w.f.Pix[5])
	}
	*w.status["b"] = apps.Normal
	w.after(time.Second, "b", "pinned")
	w.after(time.Hour, "b", "pinned")
}

func TestSkip(t *testing.T) {
	w := newWorld(t)
	w.screen("a", 1, false)
	w.screen("b", 2, true) // hidden
	w.screen("c", 3, false)
	w.cfg.Rotations["r"] = []config.Item{{Screen: "a", For: time.Minute}, {Screen: "b", For: time.Minute}, {Screen: "c", For: time.Minute}}
	w.cfg.Panels["p"] = &config.Panel{Default: "r"}

	w.after(0, "a", "default")
	w.d.Skip()
	w.after(time.Second, "c", "default")    // past b, which has nothing to show
	w.after(59*time.Second, "c", "default") // with a whole turn of its own
	w.d.Skip()
	w.after(0, "a", "default")
	w.after(time.Second, "a", "default") // once only

	// A single screen has no next one.
	w.pin = "c"
	w.after(0, "c", "pinned")
	w.d.Skip()
	w.after(0, "c", "pinned")
}

func TestScheduleAndPin(t *testing.T) {
	w := newWorld(t)
	w.screen("day", 1, false)
	w.screen("night", 2, false)
	w.screen("lunch", 3, false)
	ten := 10
	w.cfg.Panels["p"] = &config.Panel{Default: "day", Schedule: []config.Entry{
		{At: config.Span{From: 12 * 60, To: 13 * 60}, Show: "lunch"},
		{At: config.Span{From: 23 * 60, To: 7 * 60}, Show: "night", Brightness: &ten},
		{At: config.Span{From: 12*60 + 30, To: 14 * 60}, Show: "night"}, // loses to lunch until 13:00
	}}

	if info := w.after(0, "lunch", "schedule"); info.Brightness != -1 {
		t.Errorf("brightness %d outside the dimmed hours", info.Brightness)
	}
	w.after(45*time.Minute, "lunch", "schedule")
	w.after(15*time.Minute, "night", "schedule")
	w.after(time.Hour, "day", "default")
	if w.made["lunch"] != 1 || len(w.d.live) != 1 {
		t.Errorf("screens no longer wanted are still running: %v", w.d.live)
	}
	if info := w.after(9*time.Hour+30*time.Minute, "night", "schedule"); info.Brightness != 10 {
		t.Errorf("brightness %d at 23:30", info.Brightness)
	}

	// A pin replaces what is shown but not the scheduled brightness.
	w.pin = "day"
	if info := w.after(time.Hour, "day", "pinned"); info.Brightness != 10 {
		t.Errorf("brightness %d while pinned", info.Brightness)
	}
	w.pin = "gone" // a pin naming nothing is ignored
	w.after(time.Minute, "night", "schedule")

	// A panel the file does not mention shows only what is pinned.
	delete(w.cfg.Panels, "p")
	w.after(time.Minute, "", "nothing")
	w.pin = "day"
	w.after(time.Minute, "day", "pinned")
}

func TestUrgent(t *testing.T) {
	w := newWorld(t)
	w.screen("base", 1, false)
	w.screen("alarm", 2, true)
	banner := w.screen("banner", 3, true)
	banner.Urgent = config.Overlay
	eager := w.screen("music", 4, true)
	eager.Eager = true
	w.cfg.Panels["p"] = &config.Panel{Default: "base", Watch: []string{"alarm", "banner", "music"}}

	w.after(0, "base", "default")
	*w.status["alarm"] = apps.Normal // watched screens appear only when urgent
	w.after(time.Second, "base", "default")
	*w.status["alarm"] = apps.Urgent
	w.after(time.Second, "alarm", "urgent")
	*w.status["alarm"] = apps.Hidden
	w.after(time.Second, "base", "default")

	// An overlay is drawn on top of the screen it interrupts.
	*w.status["banner"] = apps.Urgent
	info := w.after(time.Second, "base", "default")
	if len(info.Over) != 1 || info.Over[0] != "banner" || w.f.Pix[0] != 3 || w.f.Pix[5] != 1 {
		t.Errorf("overlay: %+v, pixels %x %x", info, w.f.Pix[0], w.f.Pix[5])
	}
	*w.status["banner"] = apps.Hidden

	// A schedule entry can watch more screens while it applies.
	w.cfg.Panels["p"].Schedule = []config.Entry{{At: config.Span{From: 13 * 60, To: 14 * 60}, Watch: []string{"late"}}}
	w.screen("late", 5, true)
	*w.status["late"] = apps.Urgent
	w.after(time.Second, "base", "default")
	w.after(time.Hour, "late", "urgent")
	if len(w.cfg.Panels["p"].Watch) != 3 {
		t.Error("the panel's watch list was changed")
	}
	w.after(time.Hour, "base", "default")

	// An eager screen takes over as soon as it has anything to show.
	*w.status["music"] = apps.Normal
	w.after(time.Second, "music", "urgent")
	*w.status["music"] = apps.Hidden
	w.after(time.Second, "base", "default")
}

func TestNoticeAndReload(t *testing.T) {
	w := newWorld(t)
	w.screen("base", 0x010101, false)
	w.pin = "base"
	w.after(0, "base", "pinned")

	w.d.Notify(Notice{Text: "HI", Colour: 0xFF0000, Until: w.now.Add(10 * time.Second)})
	steps := *w.steps["base"]
	w.after(time.Second, "", "notice")
	if *w.steps["base"] != steps || w.f.Pix[0] != 0 {
		t.Error("a full-screen notice still drew the screen under it")
	}
	w.after(10*time.Second, "base", "pinned")

	w.d.Notify(Notice{Text: "HI", Colour: 0xFF0000, Until: w.now.Add(10 * time.Second), Overlay: true})
	w.after(time.Second, "base", "pinned")
	if rule := (16 - apps.BannerH) * 16; w.f.Pix[0] != 0x010101 || w.f.Pix[rule] != 0xFF0000 {
		t.Errorf("banner notice: top %x, banner edge %x", w.f.Pix[0], w.f.Pix[rule])
	}

	// Screens start again when told to, when their settings change and
	// when the panel changes size, and not otherwise.
	if w.made["base"] != 1 {
		t.Fatalf("base made %d times", w.made["base"])
	}
	w.d.Reload("base")
	w.draw()
	changed := *w.cfg.Screens["base"]
	changed.Key = "base, changed"
	w.cfg = &config.Config{Screens: map[string]*config.Screen{"base": &changed, "off": w.cfg.Screens["off"]}}
	w.draw()
	w.draw()
	w.f = canvas.New(32, 32)
	w.draw()
	if w.made["base"] != 4 {
		t.Errorf("base made %d times, want 4", w.made["base"])
	}
}

func TestOff(t *testing.T) {
	w := newWorld(t)
	w.screen("day", 1, false)
	w.screen("alarm", 2, true)
	w.screen("banner", 3, true).Urgent = config.Overlay
	ten := 10
	w.cfg.Panels["p"] = &config.Panel{Default: "day", Watch: []string{"alarm", "banner"}, Schedule: []config.Entry{
		{Show: "day"},
		{Brightness: &ten},
	}}
	if info := w.after(0, "day", "schedule"); info.Entry != 1 || info.Brightness != 10 {
		t.Errorf("brightness %d from entry %d", info.Brightness, info.Entry)
	}
	off := func() Info {
		return w.d.Draw(Input{Now: w.now, Dt: 0.05, Config: w.cfg, Panel: "p", Pin: w.pin, Off: true}, w.f)
	}

	// Off beats the schedule and the pin.
	w.pin = "day"
	if info := off(); info.Screen != "off" || info.Why != "off" || w.f.Pix[0] != 0 {
		t.Errorf("off shows %+v, pixel %x", info, w.f.Pix[0])
	}
	// Urgent screens and notices still appear.
	*w.status["banner"] = apps.Urgent
	if info := off(); info.Screen != "off" || len(info.Over) != 1 || w.f.Pix[0] != 3 || w.f.Pix[1] != 0 {
		t.Errorf("overlay while off: %+v, pixels %x %x", info, w.f.Pix[0], w.f.Pix[1])
	}
	*w.status["banner"] = apps.Hidden
	*w.status["alarm"] = apps.Urgent
	if info := off(); info.Screen != "alarm" || info.Why != "urgent" || w.f.Pix[1] != 2 {
		t.Errorf("takeover while off: %+v", info)
	}
	*w.status["alarm"] = apps.Hidden
	w.d.Notify(Notice{Text: "hi", Colour: 0xffffff, Until: w.now.Add(time.Minute)})
	if info := off(); info.Why != "notice" {
		t.Errorf("notice while off: %+v", info)
	}
	// And the pin is still there afterwards.
	w.d.Notify(Notice{})
	w.after(0, "day", "pinned")
}
