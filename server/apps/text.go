package apps

import (
	"strings"
	"time"

	"github.com/gouthamve/interstate75/server/canvas"
)

const (
	scrollSpeed = 20 // pixels a second
	scrollGap   = 4  // characters between the end of a scrolling line and its start
)

// line draws s in the small font across the frame at y: centred if it
// fits, otherwise scrolling round and round.
func line(f *canvas.Frame, y int, s string, colour uint32, now time.Time) {
	width := canvas.SmallWidth(s, 1)
	if width <= f.W {
		f.Small((f.W-width)/2, y, s, colour, 1)
		return
	}
	loop := width + scrollGap*canvas.SmallW
	x := -int(now.UnixMilli() * scrollSpeed / 1000 % int64(loop))
	f.Small(x, y, s, colour, 1)
	f.Small(x+loop, y, s, colour, 1)
}

// BannerH is how much of the bottom of a frame a banner covers.
const BannerH = canvas.SmallH + 3

// Banner draws text in a strip along the bottom of whatever is in f.
func Banner(f *canvas.Frame, text string, colour uint32, now time.Time) {
	top := f.H - BannerH
	f.Rect(0, top, f.W, BannerH, 0)
	f.Rect(0, top, f.W, 1, colour)
	line(f, top+3, text, colour, now)
}

// wrap breaks s into lines of at most width characters, splitting words
// only when one is longer than a line.
func wrap(s string, width int) []string {
	var lines []string
	current := ""
	for _, word := range strings.Fields(s) {
		for len([]rune(word)) > width {
			if current != "" {
				lines, current = append(lines, current), ""
			}
			r := []rune(word)
			lines, word = append(lines, string(r[:width])), string(r[width:])
		}
		switch {
		case current == "":
			current = word
		case len([]rune(current))+1+len([]rune(word)) <= width:
			current += " " + word
		default:
			lines, current = append(lines, current), word
		}
	}
	if current != "" {
		lines = append(lines, current)
	}
	return lines
}

// paragraph draws s wrapped and centred in the rows from top to bottom, in
// the larger font when it all fits and the small one otherwise. Lines that
// still do not fit are left out.
func paragraph(f *canvas.Frame, top, bottom int, s string, colour uint32) {
	if lines := wrap(s, max(1, f.W/canvas.CharW)); len(lines)*canvas.CharH <= bottom-top {
		y := top + (bottom-top-len(lines)*canvas.CharH)/2
		for i, l := range lines {
			f.TextCentered(y+i*canvas.CharH, l, colour, 1)
		}
		return
	}
	lines := wrap(s, max(1, f.W/canvas.SmallW))
	lines = lines[:min(len(lines), max(1, (bottom-top)/canvas.SmallH))]
	y := top + max(0, bottom-top-len(lines)*canvas.SmallH)/2
	for i, l := range lines {
		f.Small((f.W-canvas.SmallWidth(l, 1))/2, y+i*canvas.SmallH, l, colour, 1)
	}
}

// Notice fills the frame with a message.
func Notice(f *canvas.Frame, text string, colour uint32) {
	f.Fill(0)
	paragraph(f, 0, f.H, text, colour)
}
