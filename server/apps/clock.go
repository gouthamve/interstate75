package apps

import (
	"time"

	"github.com/gouthamve/interstate75/server/canvas"
)

// clock shows the time in the picked colour, with the date beneath when
// there is room.
type clock struct{ colour uint32 }

func (c *clock) Configure(s Settings) { c.colour = s.Color }

func (c *clock) Step(_ float64, f *canvas.Frame) {
	now := time.Now()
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
	f.TextCentered(y, text, c.colour, scale)
	if showDate {
		dim := canvas.RGB(uint8(c.colour>>16&0xFF/2), uint8(c.colour>>8&0xFF/2), uint8(c.colour&0xFF/2))
		f.TextCentered(y+canvas.CharH*scale+2, date, dim, 1)
	}
}
