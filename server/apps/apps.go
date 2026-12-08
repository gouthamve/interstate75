// Package apps holds the things a panel can show.
//
// An app is a kind of picture (a clock, a fireplace); a screen is an app
// with its settings, defined in the config file. To add an app: implement
// App in this package, give it a settings struct, and add a line to All.
package apps

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"io"
	"math/rand/v2"
	"regexp"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/gouthamve/interstate75/server/canvas"
)

// App draws one screen on one panel. Each instance is used from a single
// goroutine, and is made again whenever its settings, its files or the
// panel's size change.
type App interface {
	// Step advances by dt seconds (already scaled by the speed settings)
	// and draws the frame: all of it, or when Env.Overlay is set, only
	// what should cover the picture already there.
	Step(dt float64, f *canvas.Frame)
}

// Status is how much an app has to say right now.
type Status int

const (
	Hidden Status = iota // nothing to show: left out of rotations
	Normal               // shown in its turn
	Urgent               // shown now, ahead of everything else
)

// Relevant is implemented by apps that are not always worth showing. It is
// asked every frame, whether or not the app is on the panel, so it must be
// cheap. Apps without it are always Normal.
type Relevant interface {
	Status() Status
}

// Env is what an app knows about where it is drawing.
type Env struct {
	W, H    int
	Dir     string  // this screen's storage directory
	Overlay bool    // drawn over another screen rather than alone
	Accent  *uint32 // the colour picked for the panel on the control page
	Hass    Sources
	Transit Planner          // nil means there is none
	Grafana Grafana          // nil means there is none
	Now     func() time.Time // nil means time.Now
}

func (e Env) planner() Planner {
	if e.Transit != nil {
		return e.Transit
	}
	return NoPlanner{}
}

func (e Env) grafana() Grafana {
	if e.Grafana != nil {
		return e.Grafana
	}
	return NoGrafana{}
}

func (e Env) now() time.Time {
	if e.Now != nil {
		return e.Now()
	}
	return time.Now()
}

// Colour is a "#rrggbb" setting; when left out, the panel's picked colour
// is used.
type Colour struct {
	Set bool
	RGB uint32
}

func (c *Colour) UnmarshalYAML(n *yaml.Node) error {
	rgb, err := ParseColour(n.Value)
	if err != nil {
		return err
	}
	*c = Colour{true, rgb}
	return nil
}

// ParseColour reads "#rrggbb".
func ParseColour(s string) (uint32, error) {
	if len(s) == 7 && s[0] == '#' {
		if v, err := strconv.ParseUint(s[1:], 16, 32); err == nil {
			return uint32(v), nil
		}
	}
	return 0, fmt.Errorf("%q is not a colour like \"#ff7a18\"", s)
}

func (e Env) colour(c Colour) uint32 {
	if c.Set {
		return c.RGB
	}
	if e.Accent != nil {
		return *e.Accent
	}
	return 0xFF7A18
}

// Entity is something Home Assistant knows the state of.
type Entity struct {
	State string
	Attrs map[string]any
}

// Text returns a text attribute, or "".
func (e Entity) Text(attr string) string {
	s, _ := e.Attrs[attr].(string)
	return s
}

// Event is a calendar entry.
type Event struct {
	Start, End time.Time
	AllDay     bool
	Summary    string
	Location   string
}

// Todo is an open item on a to-do list.
type Todo struct {
	Summary string
	Due     time.Time // zero when it has no due date
	AllDay  bool      // due on a day (midnight, local time) rather than at a time
}

// Sources is the outside world as apps see it. Every method returns at
// once with what is known; nothing here waits for the network.
type Sources interface {
	// Entity reports false for unknown entities and while Home Assistant
	// cannot be reached, so that nothing stale is shown.
	Entity(id string) (Entity, bool)
	// Image returns the picture at a Home Assistant path or URL, or nil
	// until it has been fetched.
	Image(url string) image.Image
	// Events lists a calendar's coming day, soonest first.
	Events(calendar string) []Event
	// Todos lists a to-do list's open items, in the list's order.
	Todos(list string) []Todo
}

// NoSources is what apps get when Home Assistant is not configured.
type NoSources struct{}

func (NoSources) Entity(string) (Entity, bool) { return Entity{}, false }
func (NoSources) Image(string) image.Image     { return nil }
func (NoSources) Events(string) []Event        { return nil }
func (NoSources) Todos(string) []Todo          { return nil }

// Ride is one tram, train or bus of a journey.
type Ride struct {
	Line, Direction string
	From            string // the stop it is boarded at
	Depart          time.Time
	Colour, Text    uint32 // the line's colours
}

// Journey is a way of getting somewhere by public transport.
type Journey struct {
	Leave  time.Time // when to set off, the walk to the first stop included
	Arrive time.Time
	Rides  []Ride // none when it is all on foot
}

// Departure is a tram, train or bus leaving a stop.
type Departure struct {
	Line, Direction string
	At              time.Time
	Colour, Text    uint32 // the line's colours
}

// Planner finds public transport journeys and departures. Like Sources it
// answers at once with what it knows, which is nothing the first time it
// is asked.
type Planner interface {
	// Journeys lists ways from one place to another, soonest first: the
	// last few that arrive by the given time, or once it is too late for
	// those, the next few. Places are addresses or names of stops.
	Journeys(from, to string, by time.Time) []Journey
	// Departures lists what leaves a stop (a name or a stop id) in the
	// coming while, soonest first, leaving out what is cancelled.
	Departures(stop string, within time.Duration) []Departure
}

// NoPlanner is what apps get when there is no journey planner.
type NoPlanner struct{}

func (NoPlanner) Journeys(string, string, time.Time) []Journey { return nil }
func (NoPlanner) Departures(string, time.Duration) []Departure { return nil }

// Alert is a firing alert instance.
type Alert struct {
	Name, Namespace, Cluster, Severity string
	Since                              time.Time         // when it became active
	Labels                             map[string]string // all of them, those above included
}

// Shift is someone's turn on an on-call schedule.
type Shift struct {
	Schedule   string // the schedule's name, as the screen gave it
	Who        string // their email
	Start, End time.Time
}

// Page is an OnCall alert group that is firing or acknowledged.
type Page struct {
	Title, Team, Severity string
	State                 string // firing, acknowledged or silenced
	Alerts                int
	Since                 time.Time
}

// Incident is an open IRM incident.
type Incident struct {
	Title, Severity string
	Labels          []string
	Drill           bool
	Since           time.Time
}

// SLO is the state of a service level objective's error budget.
type SLO struct {
	Name, Status string  // Status is OK, BREACHING, NODATA and so on
	Budget       float64 // the share of the error budget left: 1 is all of it, below 0 is overspent
	NoData       bool    // nothing is known of the budget
	SLI          float64
	Objective    float64
}

// Grafana is a Grafana stack, as the gcx CLI sees it. Like Sources it
// answers at once with what is known. Every method takes a gcx context;
// "" is the default one. Slices are nil until there has been an answer,
// and empty, not nil, when the answer is that there is nothing.
type Grafana interface {
	// Alerts lists the firing alert instances of Grafana-managed rules, or
	// of the rules of a datasource when its uid is given.
	Alerts(context, datasource string) []Alert
	// Me is the email gcx is logged in as, or "" until it is known.
	Me(context string) string
	// Shifts lists a schedule's shifts from today on for three weeks,
	// soonest first. A name that is not a schedule's has none.
	Shifts(context, schedule string) []Shift
	// Pages lists the alert groups of the named OnCall teams, or the ones
	// for the person logged in, most recent first.
	Pages(context string, teams []string, mine bool) []Page
	// Incidents lists the open incidents, most recent first.
	Incidents(context string) []Incident
	// SLOs lists every SLO with its error budget.
	SLOs(context string) []SLO
}

// NoGrafana is what apps get without a Grafana client: nothing is ever known.
type NoGrafana struct{}

func (NoGrafana) Alerts(string, string) []Alert       { return nil }
func (NoGrafana) Me(string) string                    { return "" }
func (NoGrafana) Shifts(string, string) []Shift       { return nil }
func (NoGrafana) Pages(string, []string, bool) []Page { return nil }
func (NoGrafana) Incidents(string) []Incident         { return nil }
func (NoGrafana) SLOs(string) []SLO                   { return nil }

// Entry is one kind of app.
type Entry struct {
	Name  string
	Label string
	parse func(settings []byte) (func(Env) App, error)
}

// entry describes an app whose settings are the YAML form of C. Keys that
// C does not have are errors, and so is anything C's Check method rejects.
func entry[C any](name, label string, build func(Env, C) App) Entry {
	return Entry{name, label, func(settings []byte) (func(Env) App, error) {
		var c C
		dec := yaml.NewDecoder(bytes.NewReader(settings))
		dec.KnownFields(true)
		if err := dec.Decode(&c); err != nil && !errors.Is(err, io.EOF) {
			return nil, settingsError(name, err)
		}
		if checker, ok := any(c).(interface{ Check() error }); ok {
			if err := checker.Check(); err != nil {
				return nil, err
			}
		}
		return func(env Env) App { return build(env, c) }, nil
	}}
}

var (
	unknownField = regexp.MustCompile(`field (\S+) not found in type \S+`)
	linePrefix   = regexp.MustCompile(`^(yaml: )?line \d+: `)
)

// settingsError words a decoding error for someone editing the config
// file. Line numbers are dropped: they count from the screen, not the file.
func settingsError(app string, err error) error {
	problems := []string{err.Error()}
	var typeErr *yaml.TypeError
	if errors.As(err, &typeErr) {
		problems = typeErr.Errors
	}
	for i, p := range problems {
		p = linePrefix.ReplaceAllString(p, "")
		problems[i] = unknownField.ReplaceAllString(p, `the `+app+` app has no setting called "$1"`)
	}
	return errors.New(strings.Join(problems, "; "))
}

// none is the settings of an app that has none.
type none struct{}

var All = []Entry{
	entry("fire", "Fireplace", newFire),
	entry("rain", "Rain", newRain),
	entry("color", "Colour", newSolid),
	entry("gif", "GIF", newGif),
	entry("pics", "Photos", newPics),
	entry("clock", "Clock", newClock),
	entry("nowplaying", "Now playing", newNowPlaying),
	entry("departures", "Departures", newDepartures),
	entry("journey", "Journey", newJourney),
	entry("todo", "To-do", newTodo),
	entry("alerts", "Alerts", newAlerts),
	entry("oncall", "On call", newOncall),
	entry("oncall-now", "Who's on call", newOncallNow),
	entry("pages", "Pages", newPages),
	entry("incidents", "Incidents", newIncidents),
	entry("slo", "SLOs", newSLO),
	entry("bench", "Benchmark", func(Env, none) App { return bench{} }),
	entry("off", "Off", func(Env, none) App { return off{} }),
}

// Parse checks a screen's settings (YAML, possibly empty) for the named
// app and returns what makes instances of it.
func Parse(app string, settings []byte) (func(Env) App, error) {
	for _, e := range All {
		if e.Name == app {
			return e.parse(settings)
		}
	}
	return nil, fmt.Errorf("there is no app called %q", app)
}

// Label is the app's name as people read it.
func Label(app string) string {
	for _, e := range All {
		if e.Name == app {
			return e.Label
		}
	}
	return app
}

// StatusOf is a's status; apps that do not say are Normal.
func StatusOf(a App) Status {
	if r, ok := a.(Relevant); ok {
		return r.Status()
	}
	return Normal
}

type solid struct {
	env    Env
	colour Colour
}

func newSolid(env Env, c struct {
	Color Colour `yaml:"color"`
}) App {
	return &solid{env, c.Color}
}

func (s *solid) Step(_ float64, f *canvas.Frame) { f.Fill(s.env.colour(s.colour)) }

// off keeps the panel dark while it stays connected.
type off struct{}

func (off) Step(_ float64, f *canvas.Frame) { f.Fill(0) }

// bench fills the panel with noise: every pixel changes every frame and
// nothing compresses, so the frame rate it reaches is the link's worst case.
type bench struct{}

func (bench) Step(_ float64, f *canvas.Frame) {
	for i := range f.Pix {
		f.Pix[i] = rand.Uint32() & 0xFFFFFF
	}
}

// message fills the frame with a short notice, for apps with nothing to show.
func message(f *canvas.Frame, text string) {
	f.Fill(0)
	f.TextCentered((f.H-canvas.CharH)/2, text, canvas.RGB(110, 110, 110), 1)
}
