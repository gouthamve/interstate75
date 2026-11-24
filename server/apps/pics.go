package apps

import (
	"errors"
	"time"

	"github.com/gouthamve/interstate75/server/canvas"
)

const picFade = 0.6

// pics crossfades through the screen's stored pictures in name order. It is
// created again whenever pictures are added or removed.
type pics struct {
	env      Env
	hold     float64 // seconds per picture
	names    []string
	index    int
	current  *canvas.Frame
	incoming *canvas.Frame // set while fading
	elapsed  float64
}

type picsSettings struct {
	Hold time.Duration `yaml:"hold"` // time on each picture; 5s if left out
}

func (s picsSettings) Check() error {
	if s.Hold != 0 && s.Hold < time.Second {
		return errors.New("hold must be at least 1s")
	}
	return nil
}

func newPics(env Env, s picsSettings) App {
	p := &pics{env: env, names: PicNames(env.Dir), hold: 5}
	if s.Hold > 0 {
		p.hold = s.Hold.Seconds()
	}
	p.current = p.load(0)
	return p
}

// load returns picture i, or a black frame if it cannot be read.
func (p *pics) load(i int) *canvas.Frame {
	if i < len(p.names) {
		if f, err := loadPic(p.env.Dir, p.names[i], p.env.W, p.env.H); err == nil {
			return f
		}
	}
	return canvas.New(p.env.W, p.env.H)
}

func (p *pics) Step(dt float64, f *canvas.Frame) {
	if len(p.names) == 0 {
		message(f, "NO PICS")
		return
	}
	if len(p.names) > 1 {
		p.elapsed += dt
		if p.incoming == nil && p.elapsed >= p.hold {
			p.index = (p.index + 1) % len(p.names)
			p.incoming = p.load(p.index)
			p.elapsed = 0
		}
		if p.incoming != nil {
			if mix := uint32(p.elapsed / picFade * 256); mix < 256 {
				for i, a := range p.current.Pix {
					b := p.incoming.Pix[i]
					// Blend red and blue together, green on its own.
					rb := ((a&0xFF00FF)*(256-mix) + (b&0xFF00FF)*mix) >> 8 & 0xFF00FF
					g := ((a&0x00FF00)*(256-mix) + (b&0x00FF00)*mix) >> 8 & 0x00FF00
					f.Pix[i] = rb | g
				}
				return
			}
			p.current, p.incoming = p.incoming, nil
			p.elapsed = 0
		}
	}
	copy(f.Pix, p.current.Pix)
}
