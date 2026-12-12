package apps

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/gouthamve/interstate75/server/canvas"
)

const listPage = 6.0 // seconds a page of a list is shown for

var (
	grey    = canvas.RGB(110, 110, 110)
	dimGrey = canvas.RGB(50, 50, 50)
)

// row is one item of a list: its text wrapped onto at most two lines
// beside a coloured mark, then a detail line or a gauge if there is room.
type row struct {
	mark   uint32
	text   string
	colour uint32 // of the text; white when 0
	detail string // in grey, cut to fit
	gauge  *gauge
}

// gauge is a bar filled to a share, with a label after it.
type gauge struct {
	share  float64 // 0 to 1
	colour uint32
	label  string
}

// heading draws a title across the top of f, with a count or the like at
// the right, and returns where the rest begins. Panels too short for a
// heading and an item get none.
func heading(f *canvas.Frame, title, right string, colour, rightColour uint32) int {
	if f.H < 3*canvas.SmallH+4 {
		return 0
	}
	rightW := canvas.SmallWidth(right, 1)
	f.Small(1, 1, cut(title, max(0, (f.W-rightW-canvas.SmallW)/canvas.SmallW)), colour, 1)
	f.Small(f.W-rightW, 1, right, rightColour, 1)
	f.Rect(0, canvas.SmallH+1, f.W, 1, dimGrey)
	return canvas.SmallH + 3
}

// scrollPause is how long a page holds still before its long rows scroll.
const scrollPause = 1.0

// list draws rows from top down, as many to a page as fit, turning the
// page every listPage seconds of elapsed. A row too long for its lines
// scrolls the rest of its text along its last line, and its page stays up
// until the text has gone round once.
func list(f *canvas.Frame, top int, rows []row, elapsed float64) {
	if len(rows) == 0 {
		return
	}
	const gap = 1
	cols := max(1, (f.W-3)/canvas.SmallW)
	room := max(1, (f.H-top)/canvas.SmallH) // lines that fit below top
	type laid struct {
		row    row
		lines  []string
		extra  bool   // the detail or gauge is drawn
		scroll string // scrolled along the last line, when the text does not fit
	}
	var pages [][]laid
	y := f.H // so that the first row starts a page
	for _, r := range rows {
		lines := wrap(r.text, cols)
		if len(lines) == 0 {
			lines = []string{""}
		}
		keep := min(len(lines), 2, room)
		scroll := ""
		if len(lines) > keep {
			scroll = rest(r.text, lines, keep-1)
		}
		lines = lines[:keep]
		extra := (r.detail != "" || r.gauge != nil) && len(lines) < room
		n := len(lines)
		if extra {
			n++
		}
		if h := n*canvas.SmallH - 1; y+h > f.H || len(pages) == 0 { // the font's last row is blank
			pages, y = append(pages, nil), top
		}
		pages[len(pages)-1] = append(pages[len(pages)-1], laid{r, lines, extra, scroll})
		y += n*canvas.SmallH + gap
	}
	loop := func(s string) int { return canvas.SmallWidth(s, 1) + scrollGap*canvas.SmallW }

	// Which page is up, and for how long it has been.
	shown, since := 0, elapsed
	if len(pages) > 1 {
		durations := make([]float64, len(pages))
		total := 0.0
		for i, page := range pages {
			durations[i] = listPage
			for _, l := range page {
				if l.scroll != "" {
					durations[i] = max(durations[i], scrollPause+float64(loop(l.scroll))/scrollSpeed)
				}
			}
			total += durations[i]
		}
		since = math.Mod(elapsed, total)
		for shown < len(pages)-1 && since >= durations[shown] {
			since -= durations[shown]
			shown++
		}
	}
	offset := int(max(0, since-scrollPause) * scrollSpeed)

	y = top
	for _, l := range pages[shown] {
		n := len(l.lines)
		if l.extra {
			n++
		}
		colour := l.row.colour
		if colour == 0 {
			colour = 0xFFFFFF
		}
		for i, text := range l.lines {
			if i == len(l.lines)-1 && l.scroll != "" {
				x := 3 - offset%loop(l.scroll)
				f.Small(x, y, l.scroll, colour, 1)
				f.Small(x+loop(l.scroll), y, l.scroll, colour, 1)
				f.Rect(0, y, 3, canvas.SmallH, 0) // keep clear of the mark
			} else {
				f.Small(3, y, text, colour, 1)
			}
			y += canvas.SmallH
		}
		f.Rect(0, y-len(l.lines)*canvas.SmallH, 1, n*canvas.SmallH-1, l.row.mark)
		if l.extra {
			if g := l.row.gauge; g != nil {
				drawGauge(f, 3, y, f.W-3, *g)
			} else {
				f.Small(3, y, cut(l.row.detail, cols), grey, 1)
			}
			y += canvas.SmallH
		}
		y += gap
	}
	if len(pages) > 1 { // which page this is, as dots in the bottom corner
		for i := range pages {
			dot := canvas.RGB(60, 60, 60)
			if i == shown {
				dot = canvas.RGB(170, 170, 170)
			}
			f.Rect(f.W-2*(len(pages)-i), f.H-1, 1, 1, dot)
		}
	}
}

// rest is what of s is left after the first n of its wrapped lines.
func rest(s string, lines []string, n int) string {
	words := strings.Fields(s)
	used := 0
	for _, l := range lines[:n] {
		used += len(strings.Fields(l))
	}
	if used <= len(words) && strings.Join(words[:used], " ") == strings.Join(lines[:n], " ") {
		return strings.Join(words[used:], " ")
	}
	return strings.Join(lines[n:], " ") // a word was split across lines
}

func drawGauge(f *canvas.Frame, x, y, w int, g gauge) {
	label := canvas.SmallWidth(g.label, 1)
	bar := w - label - 2
	if bar < 4 { // no room for a bar: the label alone
		f.Small(x, y, g.label, g.colour, 1)
		return
	}
	f.Rect(x, y+1, bar, canvas.SmallH-4, dimGrey)
	f.Rect(x, y+1, int(float64(bar)*min(1, max(0, g.share))+0.5), canvas.SmallH-4, g.colour)
	f.Small(x+w-label, y, g.label, g.colour, 1)
}

// cut shortens s to at most n characters.
func cut(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// ago says how long d is, as briefly as it can: 45s, 12m, 3h, 2d.
func ago(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", max(0, int(d.Seconds())))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}

// derived keeps what was worked out from a slice until the slice is
// replaced, so that apps asked every frame do not redo it.
type derived[T, U any] struct {
	src  []T
	out  U
	done bool
}

func (d *derived[T, U]) of(src []T, work func([]T) U) U {
	same := d.done && len(src) == len(d.src) && (src == nil) == (d.src == nil) &&
		(len(src) == 0 || &src[0] == &d.src[0])
	if !same {
		d.src, d.out, d.done = src, work(src), true
	}
	return d.out
}
