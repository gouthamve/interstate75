// Package config reads the file that says what the panels show: screens
// (an app with its settings), rotations of screens, and each panel's
// schedule.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/gouthamve/interstate75/server/apps"
)

// Off is a screen that always exists and shows nothing.
const Off = "off"

// Ways for an urgent screen to appear.
const (
	Takeover = "takeover" // alone, in place of everything else
	Overlay  = "overlay"  // drawn over whatever is showing
)

type Config struct {
	HomeAssistant *HomeAssistant      `yaml:"homeassistant"`
	MQTT          *MQTT               `yaml:"mqtt"`
	Grafana       *Grafana            `yaml:"grafana"`
	Screens       map[string]*Screen  `yaml:"screens"`
	Rotations     map[string][]Item   `yaml:"rotations"`
	Panels        map[string]*Panel   `yaml:"panels"`
	order         map[string][]string // names as written in the file
}

type HomeAssistant struct {
	URL       string `yaml:"url"`
	Token     string `yaml:"token"`
	TokenFile string `yaml:"token_file"` // relative to the config file
}

// MQTT is the broker the panels are announced to Home Assistant through.
type MQTT struct {
	URL          string `yaml:"url"` // mqtt://host:1883, or mqtts:// for TLS
	Username     string `yaml:"username"`
	Password     string `yaml:"password"`
	PasswordFile string `yaml:"password_file"` // relative to the config file
	// Discovery is the topic Home Assistant looks for devices under.
	Discovery string `yaml:"discovery_prefix"`
}

// Grafana is how the Grafana screens run the gcx CLI. Without it they run
// the gcx found in PATH, in its current context.
type Grafana struct {
	GCX     string `yaml:"gcx"`     // the gcx binary, if not the one in PATH
	Context string `yaml:"context"` // gcx's context for screens that name none
}

// Screen is an app with its settings.
type Screen struct {
	ID     string
	App    string
	Speed  float64 // multiplies the panel's speed
	Urgent string  // Takeover or Overlay
	Eager  bool    // urgent whenever it has anything to show
	// Key changes when anything about the screen does, so that unchanged
	// screens can keep running across a reload.
	Key string
	New func(apps.Env) apps.App
}

// Item is one turn in a rotation.
type Item struct {
	Screen string        `yaml:"screen"`
	For    time.Duration `yaml:"for"`
}

type Panel struct {
	Default  string  `yaml:"default"`
	Schedule []Entry `yaml:"schedule"`
	// Watch lists screens that are not in the rotation but are kept
	// running, and appear when they turn urgent.
	Watch []string `yaml:"watch"`
}

// Entry is one line of a schedule: when At and Days match, the panel shows
// Show at Brightness, and watches Watch as well as the panel's own list.
// Any of them may be left out to keep what the panel had.
type Entry struct {
	At         Span     `yaml:"at"`
	Days       Days     `yaml:"days"`
	Show       string   `yaml:"show"`
	Brightness *int     `yaml:"brightness"`
	Watch      []string `yaml:"watch"`
}

// Span is a time of day range such as "07:00-09:30"; one that ends before
// it starts runs past midnight. The zero Span is the whole day.
type Span struct{ From, To int } // minutes since midnight

// Days is a set of weekdays, indexed by time.Weekday. The zero value is
// every day.
type Days struct {
	Set bool
	On  [7]bool
}

var name = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

func (s *Screen) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind != yaml.MappingNode {
		return fmt.Errorf("line %d: a screen is written as {app: ..., its settings}", n.Line)
	}
	*s = Screen{Speed: 1, Urgent: Takeover}
	rest := &yaml.Node{Kind: yaml.MappingNode}
	for i := 0; i+1 < len(n.Content); i += 2 {
		key, value := n.Content[i], n.Content[i+1]
		var err error
		switch key.Value {
		case "app":
			err = value.Decode(&s.App)
		case "speed":
			if err = value.Decode(&s.Speed); err == nil && (s.Speed < 0.1 || s.Speed > 10) {
				err = errors.New("speed must be between 0.1 and 10")
			}
		case "urgent":
			if err = value.Decode(&s.Urgent); err == nil && s.Urgent != Takeover && s.Urgent != Overlay {
				err = fmt.Errorf("urgent must be %s or %s", Takeover, Overlay)
			}
		case "eager":
			err = value.Decode(&s.Eager)
		default:
			rest.Content = append(rest.Content, key, value)
		}
		if err != nil {
			return fmt.Errorf("line %d: %w", key.Line, err)
		}
	}
	var settings []byte
	if len(rest.Content) > 0 {
		var err error
		if settings, err = yaml.Marshal(rest); err != nil {
			return err
		}
	}
	make, err := apps.Parse(s.App, settings)
	if err != nil {
		return fmt.Errorf("line %d: %s", n.Line, strings.TrimPrefix(err.Error(), "yaml: "))
	}
	s.New = make
	s.Key = fmt.Sprintf("%s %v %s %v\n%s", s.App, s.Speed, s.Urgent, s.Eager, settings)
	return nil
}

func clock(s string) (int, error) {
	t, err := time.Parse("15:04", strings.TrimSpace(s))
	if err != nil {
		return 0, fmt.Errorf("%q is not a time like 07:30", s)
	}
	return t.Hour()*60 + t.Minute(), nil
}

func (s *Span) UnmarshalYAML(n *yaml.Node) error {
	from, to, ok := strings.Cut(n.Value, "-")
	if !ok {
		return fmt.Errorf("line %d: %q is not a range like 07:00-09:30", n.Line, n.Value)
	}
	var err error
	if s.From, err = clock(from); err == nil {
		s.To, err = clock(to)
	}
	if err == nil && s.From == s.To {
		err = errors.New("the range is empty; leave out at for the whole day")
	}
	if err != nil {
		return fmt.Errorf("line %d: %w", n.Line, err)
	}
	return nil
}

var weekdays = []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}

// Days are written "mon-fri", "sat,sun" or as a list of either.
func (d *Days) UnmarshalYAML(n *yaml.Node) error {
	var parts []string
	if n.Kind == yaml.SequenceNode {
		if err := n.Decode(&parts); err != nil {
			return err
		}
	} else {
		parts = strings.Split(n.Value, ",")
	}
	*d = Days{Set: true}
	for _, part := range parts {
		from, to, isRange := strings.Cut(strings.ToLower(strings.TrimSpace(part)), "-")
		if !isRange {
			to = from
		}
		a, b := slices.Index(weekdays, strings.TrimSpace(from)), slices.Index(weekdays, strings.TrimSpace(to))
		if a < 0 || b < 0 {
			return fmt.Errorf("line %d: %q is not a day or range of days (mon, sat-sun)", n.Line, part)
		}
		for day := a; ; day = (day + 1) % 7 {
			d.On[day] = true
			if day == b {
				break
			}
		}
	}
	return nil
}

func (d Days) has(day time.Weekday) bool { return !d.Set || d.On[day] }

// Matches reports whether the entry applies at t. An entry that runs past
// midnight belongs to the day it starts on.
func (e Entry) Matches(t time.Time) bool {
	minute, today := t.Hour()*60+t.Minute(), t.Weekday()
	switch {
	case e.At == Span{}:
		return e.Days.has(today)
	case e.At.From < e.At.To:
		return minute >= e.At.From && minute < e.At.To && e.Days.has(today)
	}
	return minute >= e.At.From && e.Days.has(today) || minute < e.At.To && e.Days.has((today+6)%7)
}

// Parse reads and checks a config file's contents. dir is where a relative
// token_file or password_file is looked for.
func Parse(data []byte, dir string) (*Config, error) {
	c := &Config{}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(c); err != nil && err.Error() != "EOF" {
		return nil, errors.New(strings.TrimPrefix(err.Error(), "yaml: "))
	}
	c.readOrder(data)

	if c.Screens == nil {
		c.Screens = map[string]*Screen{}
	}
	if c.Screens[Off] == nil {
		off := &Screen{}
		if err := off.UnmarshalYAML(&yaml.Node{Kind: yaml.MappingNode, Content: []*yaml.Node{
			{Kind: yaml.ScalarNode, Value: "app"}, {Kind: yaml.ScalarNode, Value: "off"},
		}}); err != nil {
			return nil, err
		}
		c.Screens[Off] = off
	}
	for id, s := range c.Screens {
		if s == nil {
			return nil, fmt.Errorf("screen %s is empty", id)
		}
		if !name.MatchString(id) {
			return nil, fmt.Errorf("screen name %q: use up to 32 of a-z, 0-9, - and _", id)
		}
		s.ID = id
	}
	for id, items := range c.Rotations {
		if !name.MatchString(id) {
			return nil, fmt.Errorf("rotation name %q: use up to 32 of a-z, 0-9, - and _", id)
		}
		if c.Screens[id] != nil {
			return nil, fmt.Errorf("%s is the name of both a screen and a rotation", id)
		}
		if len(items) == 0 {
			return nil, fmt.Errorf("rotation %s is empty", id)
		}
		for i := range items {
			if c.Screens[items[i].Screen] == nil {
				return nil, fmt.Errorf("rotation %s: there is no screen called %q", id, items[i].Screen)
			}
			if items[i].For == 0 {
				items[i].For = 30 * time.Second
			}
			if items[i].For < time.Second {
				return nil, fmt.Errorf("rotation %s: %s is shown for under a second", id, items[i].Screen)
			}
		}
	}
	for id, p := range c.Panels {
		if p == nil {
			return nil, fmt.Errorf("panel %s is empty", id)
		}
		if p.Default != "" && !c.Has(p.Default) {
			return nil, fmt.Errorf("panel %s: default: there is no screen or rotation called %q", id, p.Default)
		}
		for _, e := range p.Schedule {
			if e.Show != "" && !c.Has(e.Show) {
				return nil, fmt.Errorf("panel %s: schedule: there is no screen or rotation called %q", id, e.Show)
			}
			if e.Show == "" && e.Brightness == nil && len(e.Watch) == 0 {
				return nil, fmt.Errorf("panel %s: a schedule entry sets none of show, brightness and watch", id)
			}
			for _, w := range e.Watch {
				if c.Screens[w] == nil {
					return nil, fmt.Errorf("panel %s: schedule: watch: there is no screen called %q", id, w)
				}
			}
			if e.Brightness != nil && (*e.Brightness < 0 || *e.Brightness > 100) {
				return nil, fmt.Errorf("panel %s: brightness must be between 0 and 100", id)
			}
		}
		for _, w := range p.Watch {
			if c.Screens[w] == nil {
				return nil, fmt.Errorf("panel %s: watch: there is no screen called %q", id, w)
			}
		}
	}
	if ha := c.HomeAssistant; ha != nil {
		if ha.URL == "" {
			return nil, errors.New("homeassistant: url is missing")
		}
		if ha.TokenFile != "" {
			path := ha.TokenFile
			if !filepath.IsAbs(path) {
				path = filepath.Join(dir, path)
			}
			token, err := os.ReadFile(path)
			if err != nil {
				return nil, fmt.Errorf("homeassistant: token_file: %w", err)
			}
			ha.Token = strings.TrimSpace(string(token))
		}
		if ha.Token == "" {
			return nil, errors.New("homeassistant: give a token or a token_file")
		}
	}
	if mq := c.MQTT; mq != nil {
		u, err := url.Parse(mq.URL)
		if err != nil || u.Host == "" || !slices.Contains([]string{"mqtt", "mqtts", "tcp", "ssl", "ws", "wss"}, u.Scheme) {
			return nil, errors.New("mqtt: url must look like mqtt://host:1883")
		}
		if mq.PasswordFile != "" {
			path := mq.PasswordFile
			if !filepath.IsAbs(path) {
				path = filepath.Join(dir, path)
			}
			password, err := os.ReadFile(path)
			if err != nil {
				return nil, fmt.Errorf("mqtt: password_file: %w", err)
			}
			mq.Password = strings.TrimSpace(string(password))
		}
		if mq.Discovery == "" {
			mq.Discovery = "homeassistant"
		}
		if strings.ContainsAny(mq.Discovery, "#+ ") || strings.HasSuffix(mq.Discovery, "/") {
			return nil, errors.New("mqtt: discovery_prefix must be a plain topic")
		}
	}
	return c, nil
}

// readOrder notes the order screens and rotations were written in, which
// decoding into maps loses.
func (c *Config) readOrder(data []byte) {
	c.order = map[string][]string{}
	var doc yaml.Node
	if yaml.Unmarshal(data, &doc) != nil || len(doc.Content) == 0 {
		return
	}
	top := doc.Content[0]
	for i := 0; i+1 < len(top.Content); i += 2 {
		section := top.Content[i+1]
		for j := 0; j+1 < len(section.Content) && section.Kind == yaml.MappingNode; j += 2 {
			c.order[top.Content[i].Value] = append(c.order[top.Content[i].Value], section.Content[j].Value)
		}
	}
}

// ScreenNames lists the screens in file order; Off, if it was not written,
// comes last.
func (c *Config) ScreenNames() []string {
	names := slices.Clone(c.order["screens"])
	if !slices.Contains(names, Off) {
		names = append(names, Off)
	}
	return names
}

// RotationNames lists the rotations in file order.
func (c *Config) RotationNames() []string { return c.order["rotations"] }

// Has reports whether name is a screen or a rotation.
func (c *Config) Has(name string) bool {
	return c.Screens[name] != nil || c.Rotations[name] != nil
}

// Items returns what showing name means: a rotation's items, or the one
// screen. It returns nil if there is nothing of that name.
func (c *Config) Items(name string) []Item {
	if items := c.Rotations[name]; items != nil {
		return items
	}
	if c.Screens[name] != nil {
		return []Item{{Screen: name}}
	}
	return nil
}

// Starter is the file written when there is none: one screen for each
// built-in app and nothing scheduled, so panels show what is picked on the
// control page.
const Starter = `# What the panels show. The server reads this file again whenever it changes.

# A screen is an app with its settings. Any screen can also set:
#   speed: 0.5          how fast it animates
#   eager: true         take over the panel whenever it has something to show
#   urgent: overlay     when urgent, draw over the current screen instead of replacing it
screens:
  fire:  {app: fire}
  rain:  {app: rain}
  clock: {app: clock}        # color: "#ff7a18" fixes its colour; otherwise the control page picks it
  color: {app: color}
  gif:   {app: gif}          # upload on the control page
  pics:  {app: pics}         # hold: 10s changes the time on each photo
  bench: {app: bench}

# A rotation shows screens in turn. Screens with nothing to show are skipped.
# rotations:
#   evening:
#     - {screen: fire, for: 5m}
#     - {screen: clock, for: 30s}

# Panels by id (shown on the control page). A panel that is not listed, or is
# pinned on the control page, shows what is picked there.
# panels:
#   abc123:
#     default: evening
#     schedule:                # the first entry that matches wins
#       - {at: "07:00-09:00", days: mon-fri, show: clock}
#       - {at: "23:00-07:00", show: off, brightness: 10}
#     watch: []                # screens outside the rotation that appear when urgent
`

// Load reads the file at path, writing the starter file first if there is
// none.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		data = []byte(Starter)
		if err = os.MkdirAll(filepath.Dir(path), 0o755); err == nil {
			err = os.WriteFile(path, data, 0o644)
		}
	}
	if err != nil {
		return nil, err
	}
	c, err := Parse(data, filepath.Dir(path))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}
