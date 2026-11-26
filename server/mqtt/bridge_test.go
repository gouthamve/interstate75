package mqtt

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/gouthamve/interstate75/server/config"
	"github.com/gouthamve/interstate75/server/device"
)

// fake is a broker that remembers what it was sent.
type fake struct {
	cfg    config.MQTT
	held   map[string]string
	count  int // messages published
	closed bool
}

func (f *fake) Connected() bool { return true }
func (f *fake) Problem() string { return "" }
func (f *fake) Close()          { f.closed = true }
func (f *fake) Publish(topic string, payload []byte) error {
	f.count++
	if len(payload) == 0 {
		delete(f.held, topic)
	} else {
		f.held[topic] = string(payload)
	}
	return nil
}

func TestBridge(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	write := func(text string, age time.Duration) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		os.Chtimes(path, time.Now(), time.Now().Add(age))
	}
	const screens = "screens: {red: {app: color, color: \"#ff0000\"}, clock: {app: clock}}\nrotations: {both: [{screen: red}, {screen: clock}]}\npanels: {p1: {default: red}}\n"
	write(screens, 0)
	saved := `[{"id":"p1","name":"Shelf","width":8,"height":8,"state":{"pin":"","speed":1,"brightness":40,"color":"#ff0000"}}]`
	if err := os.WriteFile(filepath.Join(dir, "devices.json"), []byte(saved), 0o644); err != nil {
		t.Fatal(err)
	}
	m, err := device.NewManager(device.Options{Dir: dir, FPS: 50})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.AddVirtual("Preview", 8, 8); err != nil {
		t.Fatal(err)
	}
	d := m.Get("p1")
	for deadline := time.Now().Add(3 * time.Second); d.Showing().Screen != "red"; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("nothing drawn")
		}
	}

	var brokers []*fake
	b := &Bridge{m: m}
	b.dial = func(cfg config.MQTT, fresh func(), receive func(string, []byte)) client {
		brokers = append(brokers, &fake{cfg: cfg, held: map[string]string{}})
		return brokers[len(brokers)-1]
	}

	// Nothing is dialled until the config file names a broker.
	b.sync()
	if len(brokers) != 0 {
		t.Fatal("dialled a broker nobody asked for")
	}
	reload := func(text string, age time.Duration) {
		t.Helper()
		write(text, age)
		for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			if live, _ := m.Live(); live.Config.MQTT != nil && live.Config.MQTT.Discovery == "ha" {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("config not reloaded")
			}
		}
		b.sync()
	}
	reload(screens+"mqtt: {url: \"mqtt://broker\", discovery_prefix: ha}\n", time.Second)
	if len(brokers) != 1 || brokers[0].cfg.URL != "mqtt://broker" {
		t.Fatalf("brokers %+v", brokers)
	}
	f := brokers[0]

	// The real panel is announced; the preview one is not.
	want := []string{"ha/device/i75_p1/config", "i75/p1/available", "i75/p1/light", "i75/p1/screen", "i75/p1/showing", "i75/status"}
	var got []string
	for topic := range f.held {
		got = append(got, topic)
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Fatalf("topics %v", got)
	}
	var found struct {
		Device       struct{ Name string }
		Availability []struct{ Topic string }
		Components   map[string]struct {
			Platform     string
			UniqueID     string `json:"unique_id"`
			CommandTopic string `json:"command_topic"`
			Options      []string
		}
	}
	if err := json.Unmarshal([]byte(f.held["ha/device/i75_p1/config"]), &found); err != nil {
		t.Fatal(err)
	}
	if found.Device.Name != "Shelf" || len(found.Availability) != 2 || len(found.Components) != 3 {
		t.Errorf("announced %+v", found)
	}
	if light := found.Components["light"]; light.Platform != "light" || light.UniqueID != "i75_p1_light" || light.CommandTopic != "i75/p1/light/set" {
		t.Errorf("light %+v", light)
	}
	if options := found.Components["screen"].Options; !slices.Equal(options, []string{"Auto", "both", "red", "clock", "off"}) {
		t.Errorf("screens offered: %v", options)
	}
	check := func(topic, want string) {
		t.Helper()
		if f.held[topic] != want {
			t.Errorf("%s is %s, want %s", topic, f.held[topic], want)
		}
	}
	check("i75/status", "online")
	check("i75/p1/available", "offline") // no board is connected
	check("i75/p1/light", `{"brightness":40,"state":"ON"}`)
	check("i75/p1/screen", "Auto")
	check("i75/p1/showing", `{"from":"red","showing":"red","under":null,"why":"default"}`)

	// Nothing is sent again while nothing changes.
	count := f.count
	b.sync()
	if f.count != count {
		t.Errorf("%d messages for no change", f.count-count)
	}

	// Commands from Home Assistant.
	b.receive("i75/p1/light/set", []byte(`{"state":"OFF"}`))
	check("i75/p1/light", `{"brightness":40,"state":"OFF"}`)
	if !d.Config().State.Off {
		t.Error("still on")
	}
	b.receive("i75/p1/light/set", []byte(`{"state":"ON","brightness":75}`))
	check("i75/p1/light", `{"brightness":75,"state":"ON"}`)
	b.receive("i75/p1/screen/set", []byte("clock"))
	check("i75/p1/screen", "clock")
	if d.Config().State.Pin != "clock" {
		t.Errorf("pinned to %q", d.Config().State.Pin)
	}
	b.receive("i75/p1/screen/set", []byte("nope")) // not a screen: ignored
	check("i75/p1/screen", "clock")
	b.receive("i75/p1/screen/set", []byte("Auto"))
	check("i75/p1/screen", "Auto")
	b.receive("i75/p1/light/set", []byte("junk"))
	b.receive("i75/nobody/light/set", []byte(`{"state":"OFF"}`))
	check("i75/p1/light", `{"brightness":75,"state":"ON"}`)

	// Changes made elsewhere are passed on, as is a new name.
	d.Update(map[string]any{"off": true, "name": "Desk"})
	b.sync()
	check("i75/p1/light", `{"brightness":75,"state":"OFF"}`)
	json.Unmarshal([]byte(f.held["ha/device/i75_p1/config"]), &found)
	if found.Device.Name != "Desk" {
		t.Errorf("renamed, but announced as %q", found.Device.Name)
	}

	// A broker that was away is sent everything again.
	count = f.count
	b.forget()
	b.sync()
	if f.count != count+len(want) {
		t.Errorf("%d messages after reconnecting, want %d", f.count-count, len(want))
	}

	// A removed panel is taken back.
	m.Remove("p1")
	b.sync()
	if len(f.held) != 1 || f.held["i75/status"] != "online" {
		t.Errorf("left behind: %v", f.held)
	}

	// Without the broker in the config file, the connection is closed.
	write(screens, 2*time.Second)
	for deadline := time.Now().Add(5 * time.Second); !f.closed; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("still connected")
		}
		b.sync()
	}
}
