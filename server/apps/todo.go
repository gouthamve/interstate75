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
// is due. When they do not all fit it shows them a page at a time. A small
// clock heads the list.
type todo struct {
	env     Env
	s       todoSettings
	elapsed float64 // seconds, for turning the pages
}

func newTodo(env Env, s todoSettings) App { return &todo{env: env, s: s} }

const overdueRed = 0xFF453A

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
		paragraph(f, 0, f.H, "NOTHING DUE", grey)
		return
	}
	// A small clock where the title would be, its colon blinking.
	now := a.env.now()
	clock := now.Format("15:04")
	if now.Second()%2 == 1 {
		clock = now.Format("15 04")
	}
	top := heading(f, clock, strconv.Itoa(len(items)), colour, grey)
	rows := make([]row, len(items))
	for i, it := range items {
		rows[i] = row{mark: colour, text: it.summary}
		if it.overdue {
			rows[i].mark = overdueRed
		}
	}
	list(f, top, rows, a.elapsed)
}
