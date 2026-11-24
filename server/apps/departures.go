package apps

import (
	"errors"
	"sort"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/gouthamve/interstate75/server/canvas"
)

type departuresSettings struct {
	// Entity is one or more sensors that list a stop's departures in a
	// "departures" attribute, as the Berlin transport integration
	// (github.com/vas3k/home-assistant-berlin-transport) makes them.
	Entity sensors `yaml:"entity"`
	// Within leaves out departures further off than this. 1h if left out.
	Within time.Duration `yaml:"within"`
	// Calendar is a Home Assistant calendar. When given, there is only
	// something to show in the run up to an event that has an address,
	// and then it is urgent.
	Calendar string `yaml:"calendar"`
	// Before is how long ahead of such an event that starts. 1h if left out.
	Before time.Duration `yaml:"before"`
}

// sensors is one entity id or a list of them.
type sensors []string

func (s *sensors) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		*s = sensors{n.Value}
		return nil
	}
	return n.Decode((*[]string)(s))
}

func (s departuresSettings) Check() error {
	if len(s.Entity) == 0 {
		return errors.New("entity is missing: give a departures sensor, or a list of them")
	}
	for _, id := range s.Entity {
		if id == "" {
			return errors.New("entity has an empty name in it")
		}
	}
	if s.Within < 0 || s.Before < 0 {
		return errors.New("within and before cannot be negative")
	}
	if s.Before > 0 && s.Calendar == "" {
		return errors.New("before needs a calendar")
	}
	return nil
}

// departures shows when the next trams and trains leave: a board of them
// alone, or as an overlay a strip with each line's next times. It has
// nothing to show when nothing is leaving, nor, when it follows a
// calendar, when there is nowhere to be.
type departures struct {
	env Env
	s   departuresSettings
}

func newDepartures(env Env, s departuresSettings) App {
	if s.Within == 0 {
		s.Within = time.Hour
	}
	if s.Before == 0 {
		s.Before = time.Hour
	}
	return &departures{env, s}
}

// due reports whether an event with an address starts within Before.
func (d *departures) due() bool {
	now := d.env.now()
	for _, e := range d.env.Hass.Events(d.s.Calendar) {
		if !e.AllDay && strings.TrimSpace(e.Location) != "" && e.Start.After(now) && !e.Start.After(now.Add(d.s.Before)) {
			return true
		}
	}
	return false
}

type departure struct {
	line, direction string
	at              time.Time
	badge, text     uint32 // the line's colours
}

// coming lists the departures that can still be caught, soonest first.
func (d *departures) coming() []departure {
	now := d.env.now()
	var out []departure
	for _, id := range d.s.Entity {
		sensor, _ := d.env.Hass.Entity(id)
		list, _ := sensor.Attrs["departures"].([]any)
		for _, item := range list {
			m, _ := item.(map[string]any)
			line, _ := m["line_name"].(string)
			stamp, _ := m["timestamp"].(string)
			at, err := time.Parse(time.RFC3339, stamp)
			if cancelled, _ := m["cancelled"].(bool); cancelled || err != nil || line == "" {
				continue
			}
			// The sensor is only refreshed every minute or two, so it
			// still lists what has left, or is too close to walk to.
			walk, _ := m["walking_time"].(float64)
			wait := at.Sub(now)
			if wait < time.Duration(max(walk, 0)*float64(time.Minute)) || wait > d.s.Within {
				continue
			}
			dep := departure{line: line, at: at, badge: canvas.RGB(90, 90, 90), text: 0xFFFFFF}
			dep.direction, _ = m["direction"].(string)
			if s, _ := m["color"].(string); s != "" {
				if c, err := ParseColour(s); err == nil {
					dep.badge = c
				}
			}
			if s, _ := m["text_color"].(string); s != "" {
				if c, err := ParseColour(s); err == nil {
					dep.text = c
				}
			}
			out = append(out, dep)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].at.Before(out[j].at) })
	return out
}

func (d *departures) Status() Status {
	switch {
	case len(d.coming()) == 0:
		return Hidden
	case d.s.Calendar == "":
		return Normal
	case d.due():
		return Urgent
	}
	return Hidden
}

// minutes is how long until dep leaves, as a station board counts it.
func (d *departures) minutes(dep departure) string {
	return strconv.Itoa(int(dep.at.Sub(d.env.now()) / time.Minute))
}

const badgeH = canvas.SmallH + 1

// badge draws a line's name on its colour, the top of the box at y, and
// returns the box's width. A nil frame only measures.
func badge(f *canvas.Frame, x, y int, dep departure) int {
	w := canvas.SmallWidth(dep.line, 1) + 1
	if f != nil {
		f.Rect(x, y, w, badgeH, dep.badge)
		f.Small(x+1, y+1, dep.line, dep.text, 1)
	}
	return w
}

// service is a line with its next few times.
type service struct {
	departure
	times []string
}

// strip draws the first n services with up to times times each, starting
// at x, and returns where it ended. A nil frame only measures.
func strip(f *canvas.Frame, x, y int, services []service, n, times int) int {
	for i, s := range services[:n] {
		if i > 0 {
			x += 5
		}
		x += badge(f, x, y, s.departure) + 2
		for _, t := range s.times[:min(times, len(s.times))] {
			if f != nil {
				f.Small(x, y+1, t, 0xFFFFFF, 1)
			}
			x += canvas.SmallWidth(t, 1) + 2
		}
		x -= 3 // the space after the last time
	}
	return x
}

func (d *departures) Step(_ float64, f *canvas.Frame) {
	coming := d.coming()
	if d.env.Overlay {
		d.banner(f, coming)
		return
	}
	f.Fill(0)
	if len(coming) == 0 {
		paragraph(f, 0, f.H, "NO DEPARTURES", canvas.RGB(110, 110, 110))
		return
	}
	const rowH = badgeH + 1
	coming = coming[:min(len(coming), max(1, (f.H+1)/rowH))]
	left := 0
	for _, dep := range coming {
		left = max(left, badge(nil, 0, 0, dep)+2)
	}
	y := max(0, (f.H-len(coming)*rowH+1)/2)
	for _, dep := range coming {
		badge(f, 0, y, dep)
		mins := d.minutes(dep)
		right := f.W - canvas.SmallWidth(mins, 1) + 1
		f.Small(right, y+1, mins, 0xFFFFFF, 1)
		// Where it is going, as far as there is room to say.
		if room := (right - 2 - left) / canvas.SmallW; room >= 3 {
			to := []rune(destination(dep.direction))
			f.Small(left, y+1, string(to[:min(len(to), room)]), canvas.RGB(170, 170, 170), 1)
		}
		y += rowH
	}
}

// destination shortens a direction to what tells it from the others.
func destination(s string) string {
	for _, prefix := range []string{"S+U ", "S ", "U "} {
		s = strings.TrimPrefix(s, prefix)
	}
	return strings.TrimSuffix(s, " (Berlin)")
}

// banner draws each line's next times along the bottom: two times a line
// if they all fit, else one, else as many lines as do.
func (d *departures) banner(f *canvas.Frame, coming []departure) {
	var services []service
	for _, dep := range coming {
		i := 0
		for i < len(services) && services[i].line != dep.line {
			i++
		}
		if i == len(services) {
			services = append(services, service{departure: dep})
		}
		services[i].times = append(services[i].times, d.minutes(dep))
	}
	if len(services) == 0 {
		return
	}
	n, times := len(services), 2
	if strip(nil, 0, 0, services, n, times) > f.W {
		times = 1
		for n > 1 && strip(nil, 0, 0, services, n, times) > f.W {
			n--
		}
	}
	top := f.H - BannerH
	f.Rect(0, top, f.W, BannerH, 0)
	f.Rect(0, top, f.W, 1, canvas.RGB(90, 90, 90))
	width := strip(nil, 0, 0, services, n, times)
	strip(f, max(0, (f.W-width)/2), top+2, services, n, times)
}
