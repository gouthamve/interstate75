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
	if s.Within < 0 {
		return errors.New("within cannot be negative")
	}
	return nil
}

// departures shows when the next trams and trains leave a stop: a board of
// them alone, or as an overlay a strip with each line's next times. It has
// nothing to show when nothing is leaving.
type departures struct {
	env    Env
	ids    []string
	within time.Duration
}

func newDepartures(env Env, s departuresSettings) App {
	if s.Within == 0 {
		s.Within = time.Hour
	}
	return &departures{env, s.Entity, s.Within}
}

// departure is a line on a board: a tram or train and how long is left.
type departure struct {
	line, direction string
	badge, text     uint32 // the line's colours
	mins            string // minutes left, as a station board counts them
	ink             uint32 // the colour mins is written in
}

func minutesUntil(at, now time.Time) string {
	return strconv.Itoa(int(at.Sub(now) / time.Minute))
}

// coming lists the departures that can still be caught, soonest first.
func (d *departures) coming() []departure {
	now := d.env.now()
	type timed struct {
		departure
		at time.Time
	}
	var found []timed
	for _, id := range d.ids {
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
			if wait < time.Duration(max(walk, 0)*float64(time.Minute)) || wait > d.within {
				continue
			}
			dep := departure{line: line, badge: canvas.RGB(90, 90, 90), text: 0xFFFFFF, mins: minutesUntil(at, now), ink: 0xFFFFFF}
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
			found = append(found, timed{dep, at})
		}
	}
	sort.SliceStable(found, func(i, j int) bool { return found[i].at.Before(found[j].at) })
	out := make([]departure, len(found))
	for i, f := range found {
		out[i] = f.departure
	}
	return out
}

func (d *departures) Status() Status {
	if len(d.coming()) == 0 {
		return Hidden
	}
	return Normal
}

func (d *departures) Step(_ float64, f *canvas.Frame) {
	coming := d.coming()
	if d.env.Overlay {
		timesBanner(f, coming)
		return
	}
	f.Fill(0)
	if len(coming) == 0 {
		paragraph(f, 0, f.H, "NO DEPARTURES", canvas.RGB(110, 110, 110))
		return
	}
	board(f, 0, coming)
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

// board lists departures one to a row in the frame below top, as many as
// fit: the line, where it is going as far as there is room to say, and
// the minutes left.
func board(f *canvas.Frame, top int, deps []departure) {
	const rowH = badgeH + 1
	deps = deps[:min(len(deps), max(1, (f.H-top+1)/rowH))]
	left := 0
	for _, dep := range deps {
		left = max(left, badge(nil, 0, 0, dep)+2)
	}
	y := top + max(0, (f.H-top-len(deps)*rowH+1)/2)
	for _, dep := range deps {
		badge(f, 0, y, dep)
		right := f.W - canvas.SmallWidth(dep.mins, 1) + 1
		f.Small(right, y+1, dep.mins, dep.ink, 1)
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
				f.Small(x, y+1, t, s.ink, 1)
			}
			x += canvas.SmallWidth(t, 1) + 2
		}
		x -= 3 // the space after the last time
	}
	return x
}

// timesBanner draws each line's next times in a strip along the bottom of
// whatever is in f: two times a line if they all fit, else one, else as
// many lines as do.
func timesBanner(f *canvas.Frame, deps []departure) {
	var services []service
	for _, dep := range deps {
		i := 0
		for i < len(services) && services[i].line != dep.line {
			i++
		}
		if i == len(services) {
			services = append(services, service{departure: dep})
		}
		services[i].times = append(services[i].times, dep.mins)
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
