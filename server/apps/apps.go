// Package apps holds the screens a panel can show.
//
// To add one: implement App in this package and add a line to All. The
// control page builds its buttons from that list.
package apps

import (
	"math/rand/v2"

	"github.com/gouthamve/interstate75/server/canvas"
)

// App draws one panel's picture. Each panel gets its own instance, used from
// a single goroutine.
type App interface {
	// Configure is called before the first Step and whenever settings change.
	Configure(s Settings)
	// Step advances by dt seconds (already scaled by the speed setting) and
	// draws the whole frame.
	Step(dt float64, f *canvas.Frame)
}

type Settings struct {
	Color uint32 // 0x00RRGGBB, the colour picked on the control page
}

// Env is what an app knows about the panel it is drawing for.
type Env struct {
	W, H int
	Dir  string // this panel's storage directory
}

type Entry struct {
	Name  string        `json:"name"`
	Label string        `json:"label"`
	New   func(Env) App `json:"-"`
}

var All = []Entry{
	{"fire", "Fireplace", newFire},
	{"rain", "Rain", newRain},
	{"color", "Colour", func(Env) App { return &solid{} }},
	{"gif", "GIF", newGif},
	{"pics", "Photos", newPics},
	{"clock", "Clock", func(Env) App { return &clock{} }},
	{"bench", "Benchmark", func(Env) App { return &bench{} }},
	{"off", "Off", func(Env) App { return off{} }},
}

// New returns the named app, or nil if there is none.
func New(name string, env Env) App {
	for _, e := range All {
		if e.Name == name {
			return e.New(env)
		}
	}
	return nil
}

func Exists(name string) bool {
	for _, e := range All {
		if e.Name == name {
			return true
		}
	}
	return false
}

type solid struct{ colour uint32 }

func (s *solid) Configure(c Settings)            { s.colour = c.Color }
func (s *solid) Step(_ float64, f *canvas.Frame) { f.Fill(s.colour) }

// off keeps the panel dark while it stays connected.
type off struct{}

func (off) Configure(Settings)              {}
func (off) Step(_ float64, f *canvas.Frame) { f.Fill(0) }

// bench fills the panel with noise: every pixel changes every frame and
// nothing compresses, so the frame rate it reaches is the link's worst case.
type bench struct{}

func (*bench) Configure(Settings) {}
func (*bench) Step(_ float64, f *canvas.Frame) {
	for i := range f.Pix {
		f.Pix[i] = rand.Uint32() & 0xFFFFFF
	}
}

// message fills the frame with a short notice, for apps with nothing to show.
func message(f *canvas.Frame, text string) {
	f.Fill(0)
	f.TextCentered((f.H-canvas.CharH)/2, text, canvas.RGB(110, 110, 110), 1)
}
