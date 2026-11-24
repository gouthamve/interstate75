package apps

import (
	"math/rand/v2"

	"github.com/gouthamve/interstate75/server/canvas"
)

type drop struct {
	x     int
	y     float64 // pixels; negative while still above the panel
	speed float64 // pixels per second
}

// rain is bright drops falling over fading trails.
type rain struct {
	w, h    int
	lum     []float64 // 0-255 per pixel
	drops   []drop
	palette [256]uint32
	fade    float64 // brightness lost per second; higher = shorter tails
}

func newRain(env Env) App {
	r := &rain{
		w: env.W, h: env.H,
		lum:   make([]float64, env.W*env.H),
		drops: make([]drop, max(1, 32*env.W/64)),
		fade:  1500 * 64 / float64(env.H),
	}
	for i := range r.drops {
		r.respawn(&r.drops[i])
	}
	for l := range 256 {
		sq := l * l
		r.palette[l] = canvas.RGB(uint8(170*sq/65025), uint8(215*sq/65025), uint8(14+241*l/255))
	}
	return r
}

func (r *rain) Configure(Settings) {}

func (r *rain) respawn(d *drop) {
	d.x = rand.IntN(r.w)
	d.y = -float64(rand.IntN(r.h))
	// 40-103 pixels a second on a 64-tall panel, scaled with height.
	d.speed = float64(40+rand.IntN(64)) * float64(r.h) / 64
}

func (r *rain) Step(dt float64, f *canvas.Frame) {
	dt = min(dt, 0.2)
	fade := dt * r.fade
	for i, v := range r.lum {
		r.lum[i] = max(v-fade, 0)
	}
	for i := range r.drops {
		d := &r.drops[i]
		from := d.y
		d.y += d.speed * dt
		for row := max(int(from)+1, 0); row <= int(d.y) && row < r.h; row++ {
			r.lum[row*r.w+d.x] = 255
		}
		if int(d.y) >= r.h {
			// Splash, then start again above the panel.
			if r.h >= 2 {
				if d.x > 0 {
					r.lum[(r.h-2)*r.w+d.x-1] = 150
				}
				if d.x < r.w-1 {
					r.lum[(r.h-2)*r.w+d.x+1] = 150
				}
			}
			r.respawn(d)
		}
	}
	for i, v := range r.lum {
		f.Pix[i] = r.palette[int(v)]
	}
}
