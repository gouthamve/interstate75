package apps

import (
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/gouthamve/interstate75/server/canvas"
)

type todoSettings struct {
	// Entity is a Home Assistant to-do list, such as the todo.home that
	// the Todoist integration makes of a project called Home.
	Entity string `yaml:"entity"`
	// Color marks today's items; the panel's picked colour if left out.
	Color Colour `yaml:"color"`
}

func (s todoSettings) Check() error {
	if strings.TrimSpace(s.Entity) == "" {
		return errors.New("entity is missing: give a to-do list, like todo.home")
	}
	return nil
}

// todo shows what is to be done today on a to-do list, as Todoist's Today
// does: what is overdue first, marked in red, then what is due today. Items
// without a due date are left out, and it has nothing to show when nothing
// is due. When they do not all fit it shows them a page at a time.
type todo struct {
	env     Env
	s       todoSettings
	elapsed float64 // seconds, for turning the pages
}

func newTodo(env Env, s todoSettings) App { return &todo{env: env, s: s} }

const (
	overdueRed = 0xFF453A
	todoPage   = 6.0 // seconds a page is shown for
)

type todoItem struct {
	summary string
	overdue bool
}

// today lists what is overdue, then what is due later today, each in the
// list's order.
func (a *todo) today() []todoItem {
	now := a.env.now()
	midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	tomorrow := midnight.AddDate(0, 0, 1)
	var overdue, today []todoItem
	for _, t := range a.env.Hass.Todos(a.s.Entity) {
		due := t.Due
		if t.AllDay { // the day it is due, wherever now is
			due = time.Date(due.Year(), due.Month(), due.Day(), 0, 0, 0, 0, now.Location())
		}
		switch {
		case t.Due.IsZero() || !due.Before(tomorrow):
		case t.AllDay && due.Before(midnight) || !t.AllDay && due.Before(now):
			overdue = append(overdue, todoItem{t.Summary, true})
		default:
			today = append(today, todoItem{t.Summary, false})
		}
	}
	return append(overdue, today...)
}

func (a *todo) Status() Status {
	if len(a.today()) == 0 {
		return Hidden
	}
	return Normal
}

func (a *todo) Step(dt float64, f *canvas.Frame) {
	a.elapsed += dt
	items := a.today()
	colour := a.env.colour(a.s.Color)
	if a.env.Overlay {
		if len(items) > 0 {
			summaries := make([]string, len(items))
			for i, it := range items {
				summaries[i] = it.summary
			}
			Banner(f, strings.Join(summaries, " / "), colour, a.env.now())
		}
		return
	}
	f.Fill(0)
	if len(items) == 0 {
		paragraph(f, 0, f.H, "NOTHING DUE", canvas.RGB(110, 110, 110))
		return
	}

	top := 0
	if f.H >= 3*canvas.SmallH+4 { // room for a heading and an item
		f.Small(1, 1, "TODAY", colour, 1)
		count := strconv.Itoa(len(items))
		f.Small(f.W-canvas.SmallWidth(count, 1), 1, count, canvas.RGB(110, 110, 110), 1)
		f.Rect(0, canvas.SmallH+1, f.W, 1, canvas.RGB(50, 50, 50))
		top = canvas.SmallH + 3
	}

	// Each item wrapped onto at most two lines beside its marker, as many
	// to a page as fit.
	const gap = 1
	cols := max(1, (f.W-3)/canvas.SmallW)
	type laid struct {
		item  todoItem
		lines []string
	}
	var pages [][]laid
	y := f.H // so that the first item starts a page
	for _, it := range items {
		lines := wrap(it.summary, cols)
		lines = lines[:min(len(lines), 2, max(1, (f.H-top)/canvas.SmallH))]
		if h := len(lines)*canvas.SmallH - 1; y+h > f.H || len(pages) == 0 { // the font's last row is blank
			pages, y = append(pages, nil), top
		}
		pages[len(pages)-1] = append(pages[len(pages)-1], laid{it, lines})
		y += len(lines)*canvas.SmallH + gap
	}
	shown := int(a.elapsed/todoPage) % len(pages)
	y = top
	for _, l := range pages[shown] {
		mark := colour
		if l.item.overdue {
			mark = overdueRed
		}
		f.Rect(0, y, 1, len(l.lines)*canvas.SmallH-1, mark)
		for _, text := range l.lines {
			f.Small(3, y, text, 0xFFFFFF, 1)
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
