package apps

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/gouthamve/interstate75/server/canvas"
)

type leaveSettings struct {
	Calendar string `yaml:"calendar"` // a Home Assistant calendar
	// Lead is how long before an event starts you need to set off, on top
	// of Travel. 10m if left out.
	Lead *time.Duration `yaml:"lead"`
	// Travel is a sensor giving the journey in minutes, such as a Waze or
	// Google travel time sensor. Optional.
	Travel string `yaml:"travel"`
	// Notice is how long before leaving the countdown appears. 1h if left out.
	Notice time.Duration `yaml:"notice"`
	// Located limits this to events that have a location.
	Located bool   `yaml:"located"`
	Color   Colour `yaml:"color"`
}

func (s leaveSettings) Check() error {
	switch {
	case s.Calendar == "":
		return errors.New("calendar is missing: give a calendar, such as calendar.personal")
	case s.Lead != nil && *s.Lead < 0, s.Notice < 0:
		return errors.New("lead and notice cannot be negative")
	}
	return nil
}

const leaveRed = 0xFF3B30

// leave counts down to when to set off for the next calendar event. It has
// nothing to show until Notice before then, and is urgent from the moment
// to leave until the event starts.
type leave struct {
	env Env
	s   leaveSettings
}

func newLeave(env Env, s leaveSettings) App {
	if s.Lead == nil {
		lead := 10 * time.Minute
		s.Lead = &lead
	}
	if s.Notice == 0 {
		s.Notice = time.Hour
	}
	return &leave{env, s}
}

// next returns the first event that has not started, and when to leave
// for it.
func (l *leave) next() (event Event, leaveAt time.Time, ok bool) {
	now := l.env.now()
	for _, e := range l.env.Hass.Events(l.s.Calendar) {
		if e.AllDay || !e.Start.After(now) || l.s.Located && e.Location == "" {
			continue
		}
		travel := 0.0
		if sensor, known := l.env.Hass.Entity(l.s.Travel); known {
			travel, _ = strconv.ParseFloat(sensor.State, 64)
		}
		travel = min(max(travel, 0), 24*60)
		return e, e.Start.Add(-*l.s.Lead - time.Duration(travel*float64(time.Minute))), true
	}
	return Event{}, time.Time{}, false
}

func (l *leave) Status() Status {
	_, leaveAt, ok := l.next()
	switch now := l.env.now(); {
	case !ok || now.Before(leaveAt.Add(-l.s.Notice)):
		return Hidden
	case now.Before(leaveAt):
		return Normal
	}
	return Urgent
}

func (l *leave) Step(_ float64, f *canvas.Frame) {
	event, leaveAt, ok := l.next()
	now := l.env.now()
	if !ok {
		if !l.env.Overlay {
			message(f, "NO EVENTS")
		}
		return
	}
	colour := l.env.colour(l.s.Color)
	label, count := "LEAVE IN", ""
	if wait := leaveAt.Sub(now); wait > 0 {
		minutes := int(math.Ceil(wait.Minutes()))
		count = fmt.Sprintf("%d MIN", minutes)
		if minutes >= 100 {
			count = fmt.Sprintf("%dH %02dM", minutes/60, minutes%60)
		}
	} else {
		label, count, colour = "LEAVE", "NOW", leaveRed
		if now.UnixMilli()/500%2 == 1 {
			colour = canvas.RGB(120, 28, 22) // flashes twice a second
		}
	}
	starts := event.Start.In(now.Location()).Format("15:04")
	summary := strings.TrimSpace(event.Summary)
	if summary == "" {
		summary = "EVENT"
	}

	if l.env.Overlay {
		Banner(f, label+" "+count+" - "+summary+" "+starts, colour, now)
		return
	}
	f.Fill(0)
	grey := canvas.RGB(170, 170, 170)
	if f.H < 48 { // room for two lines only
		line(f, max(0, f.H/2-canvas.SmallH), label+" "+count, colour, now)
		line(f, f.H/2+1, summary+" "+starts, grey, now)
		return
	}
	// The countdown sits in the middle at the largest size that fits,
	// with the event above it and its start time below.
	scale := max(1, min(f.W/canvas.TextWidth(count, 1), f.H/(4*canvas.CharH)))
	block := canvas.SmallH + 1 + canvas.CharH*scale
	top := (f.H - block) / 2
	f.Small((f.W-canvas.SmallWidth(label, 1))/2, top, label, grey, 1)
	f.TextCentered(top+canvas.SmallH+1, count, colour, scale)
	paragraph(f, 0, top-1, summary, 0xFFFFFF)
	line(f, f.H-canvas.SmallH, "AT "+starts, grey, now)
}
