package apps

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/gouthamve/interstate75/server/canvas"
)

// headsUp is how long before a shift the oncall screen turns urgent.
const headsUp = 15 * time.Minute

type oncallSettings struct {
	grafanaSettings `yaml:",inline"`
	// Schedules are OnCall schedules, by name, like Checkout Primary.
	Schedules []string `yaml:"schedules"`
	// User is whose shifts to show, by email; whoever gcx is logged in as
	// if left out.
	User string `yaml:"user"`
}

func (s oncallSettings) Check() error {
	if len(s.Schedules) == 0 {
		return errors.New("schedules is missing: give the OnCall schedules to look at, like [Checkout Primary]")
	}
	return nil
}

// span is a stretch of being on call: shifts that follow straight on from
// one another run together.
type span struct {
	schedule   string
	start, end time.Time
}

// duty finds, in a schedule's shifts (soonest first), the span who is on
// call now and the next one they start after now.
func duty(shifts []Shift, who string, now time.Time) (cur, next span, onNow, later bool) {
	for _, s := range shifts {
		if !strings.EqualFold(s.Who, who) || !s.End.After(now) {
			continue
		}
		switch {
		case onNow && !s.Start.After(cur.end):
			cur.end = laterOf(cur.end, s.End)
		case !onNow && !later && !s.Start.After(now):
			cur, onNow = span{s.Schedule, s.Start, s.End}, true
		case later && !s.Start.After(next.end):
			next.end = laterOf(next.end, s.End)
		case !later:
			next, later = span{s.Schedule, s.Start, s.End}, true
		}
	}
	return cur, next, onNow, later
}

func laterOf(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// me is whose shifts a screen is about.
func (s grafanaSettings) me(env Env, user string) string {
	if user != "" {
		return user
	}
	return env.grafana().Me(s.Context)
}

// onCall says where someone is on call now and next across schedules. It
// reports false while anything is still unknown.
func onCall(env Env, gcxContext string, schedules []string, who string) (cur, next span, onNow, later, known bool) {
	if who == "" {
		return
	}
	now := env.now()
	for _, name := range schedules {
		shifts := env.grafana().Shifts(gcxContext, name)
		if shifts == nil {
			return span{}, span{}, false, false, false
		}
		c, n, isNow, isLater := duty(shifts, who, now)
		if isNow && (!onNow || c.end.After(cur.end)) {
			cur, onNow = c, true
		}
		if isLater && (!later || n.start.Before(next.start)) {
			next, later = n, true
		}
	}
	return cur, next, onNow, later, true
}

// oncall shows whether I am on call, and until when, or else when I am
// next. It turns urgent shortly before a shift starts.
type oncall struct {
	env Env
	s   oncallSettings
}

func newOncall(env Env, s oncallSettings) App { return &oncall{env, s} }

func (a *oncall) state() (cur, next span, onNow, later, known bool) {
	return onCall(a.env, a.s.Context, a.s.Schedules, a.s.me(a.env, a.s.User))
}

func (a *oncall) Status() Status {
	_, next, onNow, later, known := a.state()
	switch {
	case !known:
		return Hidden
	case !onNow && later && next.start.Sub(a.env.now()) <= headsUp:
		return Urgent
	}
	return Normal
}

// textLine is a line of a column of text.
type textLine struct {
	text   string
	colour uint32
	big    bool // in the larger font, if it fits
}

// column draws lines one under another, centred across and down the
// frame, leaving out from the bottom what does not fit.
func column(f *canvas.Frame, lines []textLine, now time.Time) {
	height := func(l textLine) int {
		if l.big && canvas.TextWidth(l.text, 1) <= f.W {
			return canvas.CharH + 1
		}
		return canvas.SmallH
	}
	total, n := 0, 0
	for _, l := range lines {
		if total+height(l) > f.H {
			break
		}
		total += height(l)
		n++
	}
	y := (f.H - total) / 2
	for _, l := range lines[:n] {
		if height(l) > canvas.SmallH {
			f.TextCentered(y, l.text, l.colour, 1)
		} else {
			line(f, y, l.text, l.colour, now)
		}
		y += height(l)
	}
}

// when says when t is, as briefly as is clear from now: 15:00 today,
// Thu 15:00 this week, Mon 12 Jan further off.
func when(t, now time.Time) string {
	t = t.In(now.Location())
	y, m, d := now.Date()
	midnight := time.Date(y, m, d, 0, 0, 0, 0, now.Location())
	switch days := t.Sub(midnight); {
	case days < 24*time.Hour:
		return t.Format("15:04")
	case days < 6*24*time.Hour:
		return t.Format("Mon 15:04")
	}
	return t.Format("Mon 2 Jan")
}

// handover says when t is in at most five characters: 03:00 within a
// day, Thu within a week, 12/01 beyond.
func handover(t, now time.Time) string {
	t = t.In(now.Location())
	switch d := t.Sub(now); {
	case d < 24*time.Hour:
		return t.Format("15:04")
	case d < 6*24*time.Hour:
		return t.Format("Mon")
	}
	return t.Format("02/01")
}

// length says how long d is, to the minute for under a day: 45m, 5h20m, 3d4h.
func length(d time.Duration) string {
	d = d.Round(time.Minute)
	switch {
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		if m := int(d.Minutes()) % 60; m != 0 {
			return fmt.Sprintf("%dh%dm", int(d.Hours()), m)
		}
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	if h := int(d.Hours()) % 24; h != 0 {
		return fmt.Sprintf("%dd%dh", int(d.Hours()/24), h)
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}

func (a *oncall) Step(_ float64, f *canvas.Frame) {
	cur, next, onNow, later, known := a.state()
	now := a.env.now()
	colour := a.env.colour(a.s.Color)
	if a.env.Overlay {
		switch {
		case onNow:
			Banner(f, "ON CALL till "+when(cur.end, now)+": "+cur.schedule, red, now)
		case later && next.start.Sub(now) <= headsUp:
			Banner(f, "ON CALL IN "+length(next.start.Sub(now))+": "+next.schedule, red, now)
		}
		return
	}
	f.Fill(0)
	switch {
	case !known:
		paragraph(f, 0, f.H, asking, grey)
	case onNow:
		column(f, []textLine{
			{"ON CALL", red, true},
			{cur.schedule, 0xFFFFFF, false},
			{"till " + when(cur.end, now), colour, false},
			{length(cur.end.Sub(now)) + " left", grey, false},
		}, now)
	case later:
		column(f, []textLine{
			{"NEXT SHIFT", colour, false},
			{"in " + length(next.start.Sub(now)), 0xFFFFFF, true},
			{next.schedule, 0xFFFFFF, false},
			{when(next.start, now), grey, false},
			{"for " + length(next.end.Sub(next.start)), grey, false},
		}, now)
	default:
		column(f, []textLine{{"NOT ON CALL", green, true}, {"for 3 weeks", grey, false}}, now)
	}
}

// oncallNow shows who is on call now on each of some schedules, and when
// they hand over. I am marked out when it is me.
type oncallNow struct {
	env     Env
	s       oncallSettings
	elapsed float64
}

func newOncallNow(env Env, s oncallSettings) App { return &oncallNow{env: env, s: s} }

func (a *oncallNow) rows() ([]row, bool) {
	now := a.env.now()
	me := a.s.me(a.env, a.s.User)
	rows := make([]row, 0, len(a.s.Schedules))
	for _, name := range a.s.Schedules {
		shifts := a.env.grafana().Shifts(a.s.Context, name)
		if shifts == nil {
			return nil, false
		}
		r := row{mark: dimGrey, text: name, detail: "nobody"}
		var who []string
		var until time.Time
		for _, s := range shifts {
			if s.Start.After(now) || !s.End.After(now) {
				continue
			}
			local, _, _ := strings.Cut(s.Who, "@")
			who = append(who, local)
			if r.mark != red {
				r.mark = a.env.colour(a.s.Color)
			}
			if me != "" && strings.EqualFold(s.Who, me) {
				r.mark = red
			}
			// When the handover is: the end of this person's run of shifts.
			c, _, _, _ := duty(shifts, s.Who, now)
			if until.IsZero() || c.end.Before(until) {
				until = c.end
			}
		}
		if len(who) > 0 {
			r.detail = handover(until, now) + " " + strings.Join(who, ", ") // the time first: names are cut to fit
		}
		rows = append(rows, r)
	}
	return rows, true
}

func (a *oncallNow) Status() Status {
	if _, known := a.rows(); !known {
		return Hidden
	}
	return Normal
}

func (a *oncallNow) Step(dt float64, f *canvas.Frame) {
	a.elapsed += dt
	rows, known := a.rows()
	colour := a.env.colour(a.s.Color)
	if a.env.Overlay {
		var parts []string
		for _, r := range rows {
			parts = append(parts, r.text+": "+r.detail)
		}
		if len(parts) > 0 {
			Banner(f, strings.Join(parts, " / "), colour, a.env.now())
		}
		return
	}
	f.Fill(0)
	if !known {
		paragraph(f, 0, f.H, asking, grey)
		return
	}
	list(f, heading(f, "ON CALL", "", colour, grey), rows, a.elapsed)
}
