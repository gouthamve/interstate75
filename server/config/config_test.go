package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const sample = `
screens:
  clock: {app: clock, color: "#00ff00"}
  fire:  {app: fire, speed: 0.5}
  nudge: {app: clock, urgent: overlay, eager: true}
rotations:
  evening:
    - {screen: fire, for: 5m}
    - {screen: clock}
panels:
  abc:
    default: evening
    schedule:
      - {at: "07:00-09:30", days: mon-fri, show: clock}
      - {at: "23:00-07:00", days: [fri, sat], show: off, brightness: 10}
      - {days: "sun", brightness: 30}
    watch: [nudge]
`

func TestParse(t *testing.T) {
	c, err := Parse([]byte(sample), "")
	if err != nil {
		t.Fatal(err)
	}
	if names := c.ScreenNames(); !slices.Equal(names, []string{"clock", "fire", "nudge", "off"}) {
		t.Errorf("screens %v", names)
	}
	if fire := c.Screens["fire"]; fire.Speed != 0.5 || fire.Urgent != Takeover || fire.New == nil {
		t.Errorf("fire %+v", fire)
	}
	if nudge := c.Screens["nudge"]; nudge.Urgent != Overlay || !nudge.Eager || nudge.Speed != 1 {
		t.Errorf("nudge %+v", nudge)
	}
	if items := c.Items("evening"); len(items) != 2 || items[0].For != 5*time.Minute || items[1].For != 30*time.Second {
		t.Errorf("evening %+v", items)
	}
	if items := c.Items("clock"); len(items) != 1 || items[0].Screen != "clock" {
		t.Errorf("a screen as a target: %+v", items)
	}
	if c.Has("nope") || c.Items("nope") != nil {
		t.Error("found something that is not there")
	}

	again, _ := Parse([]byte(strings.Replace(sample, "0.5", "0.6", 1)), "")
	if again.Screens["clock"].Key != c.Screens["clock"].Key || again.Screens["fire"].Key == c.Screens["fire"].Key {
		t.Error("keys do not follow the settings")
	}
}

func TestMQTT(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "secret"), []byte("hunter2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Parse([]byte("mqtt: {url: \"mqtt://broker:1883\", username: i75, password_file: secret}"), dir)
	if err != nil {
		t.Fatal(err)
	}
	if want := (MQTT{URL: "mqtt://broker:1883", Username: "i75", Password: "hunter2", PasswordFile: "secret", Discovery: "homeassistant"}); *c.MQTT != want {
		t.Errorf("mqtt %+v", *c.MQTT)
	}
	if c, _ := Parse([]byte(sample), ""); c.MQTT != nil {
		t.Error("a broker nobody asked for")
	}
}

func TestGrafana(t *testing.T) {
	c, err := Parse([]byte(`
grafana: {gcx: /opt/homebrew/bin/gcx, context: work}
screens:
  alerts: {app: alerts, namespaces: [checkout-.*], context: dev, urgent: overlay}
`), "")
	if err != nil {
		t.Fatal(err)
	}
	if want := (Grafana{GCX: "/opt/homebrew/bin/gcx", Context: "work"}); *c.Grafana != want {
		t.Errorf("grafana %+v", *c.Grafana)
	}
	if s := c.Screens["alerts"]; s.App != "alerts" || s.Urgent != Overlay || s.New == nil {
		t.Errorf("alerts %+v", s)
	}
	if _, err := Parse([]byte("grafana: {token: x}"), ""); err == nil {
		t.Error("an unknown grafana setting was accepted")
	}
}

func TestSchedule(t *testing.T) {
	c, err := Parse([]byte(sample), "")
	if err != nil {
		t.Fatal(err)
	}
	at := func(day, clock string) time.Time { // the week of Monday 2 November 2026
		t.Helper()
		when, err := time.Parse("Mon 2 Jan 2006 15:04", day+" Nov 2026 "+clock)
		if err != nil {
			t.Fatal(err)
		}
		return when
	}
	morning, night, sunday := c.Panels["abc"].Schedule[0], c.Panels["abc"].Schedule[1], c.Panels["abc"].Schedule[2]
	for _, test := range []struct {
		entry Entry
		when  time.Time
		want  bool
	}{
		{morning, at("Mon 2", "07:00"), true},
		{morning, at("Mon 2", "06:59"), false},
		{morning, at("Fri 6", "09:29"), true},
		{morning, at("Fri 6", "09:30"), false},
		{morning, at("Sat 7", "08:00"), false},
		{night, at("Fri 6", "23:00"), true},
		{night, at("Fri 6", "22:59"), false},
		{night, at("Sat 7", "03:00"), true},  // Friday's night
		{night, at("Sun 8", "06:59"), true},  // Saturday's night
		{night, at("Sun 8", "23:30"), false}, // Sunday is not listed
		{night, at("Fri 6", "03:00"), false}, // Thursday's night is not listed
		{sunday, at("Sun 8", "12:00"), true},
		{sunday, at("Mon 2", "12:00"), false},
	} {
		if got := test.entry.Matches(test.when); got != test.want {
			t.Errorf("%+v at %s: %v", test.entry.At, test.when.Format("Mon 15:04"), got)
		}
	}
}

func TestErrors(t *testing.T) {
	for config, want := range map[string]string{
		"screens: {a: {app: nope}}":                                       "no app called",
		"screens: {a: {app: clock, colour: red}}":                         "colour",
		"screens: {a: {app: clock, color: red}}":                          "not a colour",
		"screens: {a: {app: clock, urgent: loud}}":                        "urgent must be",
		"screens: {Bad Name: {app: clock}}":                               "screen name",
		"screans: {}":                                                     "screans",
		"rotations: {r: [{screen: nope}]}":                                `no screen called "nope"`,
		"rotations: {r: []}":                                              "empty",
		"rotations: {off: [{screen: off}]}":                               "both a screen and a rotation",
		"rotations: {r: [{screen: off, for: 10ms}]}":                      "under a second",
		"panels: {p: {default: nope}}":                                    "no screen or rotation",
		"panels: {p: {schedule: [{at: \"25:00-07:00\", show: off}]}}":     "not a time",
		"panels: {p: {schedule: [{at: \"07:00\", show: off}]}}":           "not a range",
		"panels: {p: {schedule: [{days: someday, show: off}]}}":           "not a day",
		"panels: {p: {schedule: [{at: \"07:00-08:00\"}]}}":                "none of show, brightness and watch",
		"panels: {p: {schedule: [{at: \"07:00-08:00\", watch: [nope]}]}}": "no screen called \"nope\"",
		"panels: {p: {schedule: [{brightness: 300}]}}":                    "between 0 and 100",
		"panels: {p: {watch: [nope]}}":                                    "watch",
		"homeassistant: {url: \"http://ha\"}":                             "token",
		"homeassistant: {token: x}":                                       "url is missing",
		"mqtt: {username: x}":                                             "mqtt: url",
		"mqtt: {url: \"broker:1883\"}":                                    "mqtt: url",
		"mqtt: {url: \"mqtt://broker\", password_file: nope}":             "password_file",
		"mqtt: {url: \"mqtt://broker\", discovery_prefix: \"ha/#\"}":      "discovery_prefix",
	} {
		if _, err := Parse([]byte(config), ""); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s\n\tgot %v, want an error mentioning %q", config, err, want)
		}
	}
}

func TestStarter(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "config.yaml")
	c, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if names := c.ScreenNames(); len(names) != 8 || names[0] != "fire" {
		t.Errorf("starter screens %v", names)
	}
	if again, err := Load(path); err != nil || len(again.Screens) != 8 {
		t.Errorf("reading the written file: %v", err)
	}
}
