package apps

import (
	"errors"
	"strings"
	"time"

	"github.com/gouthamve/interstate75/server/canvas"
)

type journeySettings struct {
	Calendar string `yaml:"calendar"` // a Home Assistant calendar
	// From is where journeys start: an address or a stop's name, as you
	// would type it into the BVG or VBB journey planner.
	From string `yaml:"from"`
	// Before is how long ahead of the last moment to set off this
	// appears. 30m if left out.
	Before time.Duration `yaml:"before"`
	// Early is how long before an event starts to be there. 5m if left out.
	Early *time.Duration `yaml:"early"`
}

func (s journeySettings) Check() error {
	switch {
	case s.Calendar == "":
		return errors.New("calendar is missing: give a calendar, such as calendar.personal")
	case strings.TrimSpace(s.From) == "":
		return errors.New("from is missing: give the address or stop that journeys start from")
	case s.Before < 0, s.Early != nil && *s.Early < 0:
		return errors.New("before and early cannot be negative")
	}
	return nil
}

const lateRed = 0xFF3B30

// journey shows how to get to the next calendar event that has an
// address: the line to take and how many minutes are left to set off for
// each of the last connections that arrive in time. It has nothing to
// show until Before ahead of the last of them, and is urgent from then
// until the event starts. Once none arrives in time it shows the next
// ones anyway, in red.
type journey struct {
	env Env
	s   journeySettings
}

func newJourney(env Env, s journeySettings) App {
	if s.Before == 0 {
		s.Before = 30 * time.Minute
	}
	if s.Early == nil {
		early := 5 * time.Minute
		s.Early = &early
	}
	return &journey{env, s}
}

// options returns the next event with an address and the connections
// worth showing for it, soonest first. due says whether it is time to
// show them.
func (j *journey) options() (event Event, deps []departure, due bool) {
	now := j.env.now()
	for _, e := range j.env.Hass.Events(j.s.Calendar) {
		if e.AllDay || strings.TrimSpace(e.Location) == "" || !e.Start.After(now) {
			continue
		}
		by := e.Start.Add(-*j.s.Early)
		var onTime, late []Journey
		for _, trip := range j.env.planner().Journeys(j.s.From, e.Location, by) {
			switch {
			case trip.Leave.Before(now):
			case trip.Arrive.After(by):
				late = append(late, trip)
			default:
				onTime = append(onTime, trip)
			}
		}
		show, ink := onTime[max(0, len(onTime)-3):], uint32(0xFFFFFF)
		if len(onTime) > 0 {
			due = !now.Before(onTime[len(onTime)-1].Leave.Add(-j.s.Before))
		} else {
			show, ink, due = late[:min(len(late), 2)], lateRed, len(late) > 0
		}
		for _, trip := range show {
			dep := departure{line: "WALK", badge: canvas.RGB(90, 90, 90), text: 0xFFFFFF, mins: minutesUntil(trip.Leave, now), ink: ink}
			if len(trip.Rides) > 0 {
				ride := trip.Rides[0]
				dep.line, dep.direction, dep.badge, dep.text = ride.Line, ride.Direction, ride.Colour, ride.Text
			}
			deps = append(deps, dep)
		}
		return e, deps, due
	}
	return Event{}, nil, false
}

func (j *journey) Status() Status {
	if _, _, due := j.options(); due {
		return Urgent
	}
	return Hidden
}

func (j *journey) Step(_ float64, f *canvas.Frame) {
	event, deps, _ := j.options()
	if j.env.Overlay {
		timesBanner(f, deps)
		return
	}
	f.Fill(0)
	if len(deps) == 0 {
		paragraph(f, 0, f.H, "NO JOURNEY", canvas.RGB(110, 110, 110))
		return
	}
	now := j.env.now()
	title := event.Start.In(now.Location()).Format("15:04") + " " + strings.TrimSpace(event.Summary)
	top := 0
	if f.H >= 2*canvas.SmallH+badgeH+2 { // room for the event above the rows
		line(f, 1, title, canvas.RGB(170, 170, 170), now)
		top = canvas.SmallH + 2
	}
	board(f, top, deps)
}
