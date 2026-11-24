package apps

import (
	"math/rand/v2"

	"github.com/gouthamve/interstate75/server/canvas"
)

// fire is a cellular flame: each cell takes the average of the cells beneath
// it, minus some cooling, above two hidden rows of embers.
type fire struct {
	w, h    int
	heat    []uint8 // h visible rows, then two ember rows
	palette [256]uint32
	ticks   float64 // simulation steps per second
	cooling int     // higher = shorter flames
	pending float64
	seed    uint32
}

func newFire(env Env) App {
	f := &fire{
		w: env.W, h: env.H,
		heat: make([]uint8, env.W*(env.H+2)),
		// Tuned on a 64-row panel; both scale with height so the flames fill
		// the same share of the panel and rise at the same apparent speed.
		ticks:   30 * float64(env.H) / 64,
		cooling: max(1, 12*64/env.H),
		seed:    rand.Uint32() | 1,
	}
	for h := range 256 {
		f.palette[h] = canvas.RGB(
			uint8(min(255, h*3)),
			uint8(min(255, max(0, h-70)*2)),
			uint8(min(255, max(0, h-190)*3)),
		)
	}
	return f
}

func (f *fire) Configure(Settings) {}

func (f *fire) next() int {
	f.seed = f.seed*1664525 + 1013904223
	return int(f.seed >> 16 & 0xFF)
}

func (f *fire) tick() {
	w, n := f.w, f.w*f.h
	for i := n; i < n+2*w; i++ {
		if r := f.next(); r > 100 {
			f.heat[i] = 255
		} else {
			f.heat[i] = uint8(r)
		}
	}
	for i := 0; i < n; i++ {
		x := i % w
		below := i + w
		left, right := below, below
		if x > 0 {
			left--
		}
		if x < w-1 {
			right++
		}
		v := (int(f.heat[left]) + int(f.heat[below]) + int(f.heat[right]) + int(f.heat[below+w])) >> 2
		v -= f.next() * f.cooling >> 8
		f.heat[i] = uint8(max(v, 0))
	}
}

func (f *fire) Step(dt float64, frame *canvas.Frame) {
	f.pending += dt * f.ticks
	ticks := int(f.pending)
	f.pending -= float64(ticks)
	for range min(ticks, 8) {
		f.tick()
	}
	for i := range frame.Pix {
		frame.Pix[i] = f.palette[f.heat[i]]
	}
}
