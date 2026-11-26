// Package mqtt announces the panels to Home Assistant through an MQTT
// broker: each becomes a device with a light (on, off and brightness), a
// choice of screen and a sensor saying what it shows.
package mqtt

import (
	"encoding/json"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/gouthamve/interstate75/server/config"
	"github.com/gouthamve/interstate75/server/device"
)

const (
	// Topics the panels' states and commands live under.
	base   = "i75"
	status = base + "/status" // online while the server is connected
	// Auto is the choice of screen that follows the schedule.
	Auto = "Auto"
)

// client is a connection to a broker.
type client interface {
	// Connected reports whether messages can be sent, trying to connect
	// if they cannot.
	Connected() bool
	// Problem says why it is not connected, or "".
	Problem() string
	// Publish sends a message for the broker to keep; an empty one makes
	// it forget the topic.
	Publish(topic string, payload []byte) error
	Close()
}

// dialer starts a connection. fresh is called whenever the broker has been
// connected to, and receive with each command sent to a panel.
type dialer func(cfg config.MQTT, fresh func(), receive func(topic string, payload []byte)) client

// Bridge keeps a broker up to date with the panels of a Manager, and
// applies the commands sent through it.
type Bridge struct {
	m    *device.Manager
	dial dialer

	mu     sync.Mutex
	cfg    config.MQTT
	client client
	sent   map[string]string // what the broker holds, by topic
}

// Run keeps the broker named in the config file, if any, up to date with
// m's panels. It does not return.
func Run(m *device.Manager) {
	b := &Bridge{m: m, dial: dial}
	for range time.Tick(time.Second) {
		b.sync()
	}
}

// sync connects to the broker in the config file if that has changed, and
// sends whatever is different from what the broker was last sent.
func (b *Bridge) sync() {
	b.mu.Lock()
	defer b.mu.Unlock()
	live, _ := b.m.Live()
	var want config.MQTT
	if live.Config.MQTT != nil {
		want = *live.Config.MQTT
	}
	if want != b.cfg {
		if b.client != nil {
			b.client.Close()
		}
		b.cfg, b.client, b.sent = want, nil, map[string]string{}
		if want.URL != "" {
			b.client = b.dial(want, b.forget, b.receive)
		}
	}
	if b.client == nil {
		b.m.SetMQTTProblem("")
		return
	}
	connected := b.client.Connected()
	b.m.SetMQTTProblem(b.client.Problem())
	if !connected {
		return
	}

	topics := b.topics(live)
	for topic, payload := range topics {
		if held, ok := b.sent[topic]; ok && held == payload {
			continue
		}
		if err := b.client.Publish(topic, []byte(payload)); err != nil {
			log.Printf("mqtt: %s: %v", topic, err)
			return
		}
		b.sent[topic] = payload
	}
	// What is left belongs to panels that have been removed.
	for topic := range b.sent {
		if _, ok := topics[topic]; ok {
			continue
		}
		if err := b.client.Publish(topic, nil); err != nil {
			log.Printf("mqtt: %s: %v", topic, err)
			return
		}
		delete(b.sent, topic)
	}
}

// forget has everything sent again: a broker that was away may have lost it.
func (b *Bridge) forget() {
	b.mu.Lock()
	clear(b.sent)
	b.mu.Unlock()
}

type dict = map[string]any

// topics is everything the broker should hold.
func (b *Bridge) topics(live *device.Live) map[string]string {
	options := []string{Auto}
	for _, show := range live.Shows() {
		options = append(options, show.Name)
	}
	encode := func(v any) string {
		data, _ := json.Marshal(v)
		return string(data)
	}

	topics := map[string]string{status: "online"}
	for _, d := range b.m.List() {
		cfg := d.Config()
		if cfg.Virtual {
			continue
		}
		id, root := base+"_"+cfg.ID, base+"/"+cfg.ID
		maker := dict{"identifiers": []string{id}, "name": cfg.Name, "manufacturer": "Pimoroni", "model": "Interstate 75 W"}
		if fw := d.Board().FW; fw != "" {
			maker["sw_version"] = fw
		}
		topics[b.cfg.Discovery+"/device/"+id+"/config"] = encode(dict{
			"device":            maker,
			"origin":            dict{"name": "interstate75", "support_url": "https://github.com/gouthamve/interstate75"},
			"availability":      []dict{{"topic": status}, {"topic": root + "/available"}},
			"availability_mode": "all",
			"components": dict{
				"light": dict{
					"platform": "light", "schema": "json", "name": nil, "unique_id": id + "_light",
					"state_topic": root + "/light", "command_topic": root + "/light/set",
					"brightness": true, "brightness_scale": 100, "supported_color_modes": []string{"brightness"},
					"icon": "mdi:led-strip-variant",
				},
				"screen": dict{
					"platform": "select", "name": "Screen", "unique_id": id + "_screen",
					"state_topic": root + "/screen", "command_topic": root + "/screen/set",
					"options": options, "icon": "mdi:view-carousel",
				},
				"showing": dict{
					"platform": "sensor", "name": "Showing", "unique_id": id + "_showing",
					"state_topic": root + "/showing", "value_template": "{{ value_json.showing }}",
					"json_attributes_topic": root + "/showing", "icon": "mdi:television-ambient-light",
				},
			},
		})

		available := "offline"
		if d.Stats().Connected {
			available = "online"
		}
		topics[root+"/available"] = available

		light := dict{"state": "ON", "brightness": d.Brightness()}
		if cfg.State.Off {
			light["state"] = "OFF"
		}
		topics[root+"/light"] = encode(light)

		// A pin that the config file no longer has is not followed either.
		screen := Auto
		if live.Config.Has(cfg.State.Pin) {
			screen = cfg.State.Pin
		}
		topics[root+"/screen"] = screen

		info := d.Showing()
		showing := info.Screen
		if showing == "" {
			showing = info.Why // a notice, or nothing
		}
		topics[root+"/showing"] = encode(dict{"showing": showing, "why": info.Why, "from": info.Target, "under": info.Over})
	}
	return topics
}

// receive applies a command sent to a panel, and reports the result.
func (b *Bridge) receive(topic string, payload []byte) {
	parts := strings.Split(topic, "/")
	if len(parts) != 4 || parts[0] != base || parts[3] != "set" {
		return
	}
	d := b.m.Get(parts[1])
	if d == nil {
		return
	}
	changes := map[string]any{}
	switch parts[2] {
	case "light":
		var command struct {
			State      string   `json:"state"`
			Brightness *float64 `json:"brightness"`
		}
		if err := json.Unmarshal(payload, &command); err != nil {
			log.Printf("mqtt: %s: %v", topic, err)
			return
		}
		switch command.State {
		case "ON":
			changes["off"] = false
		case "OFF":
			changes["off"] = true
		}
		if command.Brightness != nil {
			changes["brightness"] = *command.Brightness
		}
	case "screen":
		pin := string(payload)
		if pin == Auto {
			pin = ""
		}
		changes["pin"] = pin
	default:
		return
	}
	if err := d.Update(changes); err != nil {
		log.Printf("mqtt: %s: %v", topic, err)
	}
	b.sync()
}
