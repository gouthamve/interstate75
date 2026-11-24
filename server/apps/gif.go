package apps

import (
	"os"

	"github.com/gouthamve/interstate75/server/canvas"
)

// gifApp plays the panel's uploaded animation. It is created again after
// each upload, so it reads the file once.
type gifApp struct {
	frames []animFrame
	index  int
	wait   float64
}

func newGif(env Env) App {
	g := &gifApp{}
	if data, err := os.ReadFile(animPath(env.Dir)); err == nil {
		g.frames, _ = decodeAnim(data, env.W, env.H)
	}
	return g
}

func (g *gifApp) Configure(Settings) {}

func (g *gifApp) Step(dt float64, f *canvas.Frame) {
	if len(g.frames) == 0 {
		message(f, "NO GIF")
		return
	}
	g.wait += dt
	for skipped := 0; g.wait >= g.frames[g.index].delay && skipped < 8; skipped++ {
		g.wait -= g.frames[g.index].delay
		g.index = (g.index + 1) % len(g.frames)
	}
	if g.wait >= g.frames[g.index].delay {
		g.wait = 0 // too far behind: don't try to catch up
	}
	copy(f.Pix, g.frames[g.index].frame.Pix)
}
