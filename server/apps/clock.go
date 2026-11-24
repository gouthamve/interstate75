package apps

import (
	"github.com/gouthamve/interstate75/server/canvas"
)

// clock shows the time in the picked colour, with the date beneath when
// there is room.
type clock struct {
	env    Env
	colour Colour
}

func newClock(env Env, c struct {
	Color Colour `yaml:"color"`
}) App {
	return &clock{env, c.Color}
}

func (c *clock) Step(_ float64, f *canvas.Frame) {
	now, colour := c.env.now(), c.env.colour(c.colour)
	text := now.Format("15:04")
	if now.Second()%2 == 1 {
		text = now.Format("15 04")
	}
	scale := max(1, min(f.W/canvas.TextWidth(text, 1), f.H/(2*canvas.CharH)))
	date := now.Format("Mon 2 Jan")
	showDate := canvas.TextWidth(date, 1) <= f.W && f.H >= canvas.CharH*(scale+1)+4
	height := canvas.CharH * scale
	if showDate {
		height += canvas.CharH + 2
	}
	y := (f.H - height) / 2
	f.Fill(0)
	f.TextCentered(y, text, colour, scale)
	if showDate {
		dim := canvas.RGB(uint8(colour>>16&0xFF/2), uint8(colour>>8&0xFF/2), uint8(colour&0xFF/2))
		f.TextCentered(y+canvas.CharH*scale+2, date, dim, 1)
	}
}
