// Package web is the control page and its API.
package web

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/coder/websocket"

	"github.com/gouthamve/interstate75/server/apps"
	"github.com/gouthamve/interstate75/server/config"
	"github.com/gouthamve/interstate75/server/device"
	"github.com/gouthamve/interstate75/server/director"
)

//go:embed index.html
var index []byte

type server struct{ m *device.Manager }

// Handler serves the control page and API for the panels in m.
func Handler(m *device.Manager) http.Handler {
	s := server{m}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Write(index)
	})
	mux.HandleFunc("GET /api/shows", s.shows)
	mux.HandleFunc("GET /api/devices", s.list)
	mux.HandleFunc("POST /api/devices", s.create)
	mux.HandleFunc("DELETE /api/devices/{id}", s.device(func(w http.ResponseWriter, r *http.Request, d *device.Device) {
		m.Remove(d.ID())
		s.list(w, r)
	}))
	mux.HandleFunc("GET /api/devices/{id}/state", s.device(func(w http.ResponseWriter, r *http.Request, d *device.Device) {
		reply(w, describe(d))
	}))
	mux.HandleFunc("POST /api/devices/{id}/state", s.device(s.update))
	mux.HandleFunc("GET /api/devices/{id}/preview", s.device(preview))
	mux.HandleFunc("POST /api/devices/{id}/notify", s.device(func(w http.ResponseWriter, r *http.Request, d *device.Device) {
		s.notify(w, r, []*device.Device{d})
	}))
	mux.HandleFunc("POST /api/notify", func(w http.ResponseWriter, r *http.Request) { s.notify(w, r, m.List()) })
	mux.HandleFunc("POST /api/screens/{id}/gif", s.screen("gif", s.gif))
	mux.HandleFunc("GET /api/screens/{id}/pics", s.screen("pics", s.listPics))
	mux.HandleFunc("POST /api/screens/{id}/pics", s.screen("pics", s.addPic))
	mux.HandleFunc("DELETE /api/screens/{id}/pics", s.screen("pics", s.removePics))
	mux.HandleFunc("GET /api/screens/{id}/pics/{name}", s.screen("pics", s.pic))
	mux.HandleFunc("DELETE /api/screens/{id}/pics/{name}", s.screen("pics", s.removePics))
	return mux
}

// show is something a panel can be pinned to.
type show struct {
	Name     string `json:"name"`
	Label    string `json:"label"`
	App      string `json:"app,omitempty"` // for a screen
	Rotation bool   `json:"rotation"`
}

// shows lists the rotations and screens in the config file, and what is
// wrong with the file if it could not be read after a change.
func (s server) shows(w http.ResponseWriter, r *http.Request) {
	live, problem := s.m.Live()
	out := []show{}
	for _, name := range live.Config.RotationNames() {
		out = append(out, show{Name: name, Label: name, Rotation: true})
	}
	for _, name := range live.Config.ScreenNames() {
		app := live.Config.Screens[name].App
		label := name
		if name == app {
			label = apps.Label(app)
		}
		out = append(out, show{Name: name, Label: label, App: app})
	}
	reply(w, map[string]any{"shows": out, "error": problem, "homeassistant": s.m.HassProblem()})
}

// screen wraps a handler for the uploads of a screen that runs app; the
// handler is given the screen's name.
func (s server) screen(app string, h func(http.ResponseWriter, *http.Request, string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		live, _ := s.m.Live()
		id := r.PathValue("id")
		if sc := live.Config.Screens[id]; sc == nil || sc.App != app {
			fail(w, http.StatusNotFound, "no such "+app+" screen")
			return
		}
		h(w, r, id)
	}
}

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{"error": message})
}

type handler func(http.ResponseWriter, *http.Request, *device.Device)

func (s server) device(h handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		d := s.m.Get(r.PathValue("id"))
		if d == nil {
			fail(w, http.StatusNotFound, "no such panel")
			return
		}
		h(w, r, d)
	}
}

// description is a panel as the page sees it: settings, size and link state.
type description struct {
	device.State
	ID      string `json:"id"`
	Name    string `json:"name"`
	Width   int    `json:"width"`
	Height  int    `json:"height"`
	Virtual bool   `json:"virtual"`
	device.Stats
	Showing director.Info `json:"showing"`
}

func describe(d *device.Device) description {
	cfg := d.Config()
	return description{cfg.State, cfg.ID, cfg.Name, cfg.W, cfg.H, cfg.Virtual, d.Stats(), d.Showing()}
}

func (s server) list(w http.ResponseWriter, r *http.Request) {
	out := []description{}
	for _, d := range s.m.List() {
		out = append(out, describe(d))
	}
	reply(w, out)
}

func (s server) create(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name          string
		Width, Height int
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1024)).Decode(&req); err != nil {
		fail(w, http.StatusBadRequest, "expected JSON")
		return
	}
	d, err := s.m.AddVirtual(req.Name, req.Width, req.Height)
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	reply(w, describe(d))
}

func (s server) update(w http.ResponseWriter, r *http.Request, d *device.Device) {
	var changes map[string]any
	if err := json.NewDecoder(io.LimitReader(r.Body, 1024)).Decode(&changes); err != nil {
		fail(w, http.StatusBadRequest, "expected a JSON object")
		return
	}
	if err := d.Update(changes); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	reply(w, describe(d))
}

// notify shows a message on panels for a while: a way in for Home
// Assistant automations and anything else that can make a request.
func (s server) notify(w http.ResponseWriter, r *http.Request, panels []*device.Device) {
	req := struct {
		Text    string
		Color   string
		Seconds float64
		As      string
	}{Color: "#ffffff", Seconds: 10, As: config.Takeover}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		fail(w, http.StatusBadRequest, "expected a JSON object")
		return
	}
	colour, err := apps.ParseColour(req.Color)
	switch {
	case err != nil:
		fail(w, http.StatusBadRequest, err.Error())
	case req.Text == "" || len(req.Text) > 200:
		fail(w, http.StatusBadRequest, "text must be 1 to 200 characters")
	case req.Seconds < 1 || req.Seconds > 3600:
		fail(w, http.StatusBadRequest, "seconds must be between 1 and 3600")
	case req.As != config.Takeover && req.As != config.Overlay:
		fail(w, http.StatusBadRequest, "as must be takeover or overlay")
	default:
		for _, d := range panels {
			d.Notify(director.Notice{
				Text: req.Text, Colour: colour, Overlay: req.As == config.Overlay,
				Until: time.Now().Add(time.Duration(req.Seconds * float64(time.Second))),
			})
		}
		reply(w, map[string]int{"panels": len(panels)})
	}
}

// upload reads a request body of at most apps.MaxUpload bytes.
func upload(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, apps.MaxUpload))
	if err != nil {
		fail(w, http.StatusRequestEntityTooLarge, "file too large")
		return nil, false
	}
	return data, true
}

func (s server) gif(w http.ResponseWriter, r *http.Request, screen string) {
	data, ok := upload(w, r)
	if !ok {
		return
	}
	if err := apps.SaveAnim(s.m.ScreenDir(screen), data); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	s.m.Reload(screen)
	reply(w, map[string]string{"screen": screen})
}

func (s server) listPics(w http.ResponseWriter, r *http.Request, screen string) {
	reply(w, map[string]any{"pics": apps.PicNames(s.m.ScreenDir(screen)), "max": apps.MaxPics})
}

func (s server) addPic(w http.ResponseWriter, r *http.Request, screen string) {
	data, ok := upload(w, r)
	if !ok {
		return
	}
	if _, err := apps.AddPic(s.m.ScreenDir(screen), data); errors.Is(err, apps.ErrFull) {
		fail(w, http.StatusInsufficientStorage, err.Error())
		return
	} else if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	s.m.Reload(screen)
	s.listPics(w, r, screen)
}

func (s server) pic(w http.ResponseWriter, r *http.Request, screen string) {
	name := r.PathValue("name")
	if !apps.ValidPic(name) {
		fail(w, http.StatusNotFound, "not found")
		return
	}
	http.ServeFile(w, r, apps.PicPath(s.m.ScreenDir(screen), name))
}

func (s server) removePics(w http.ResponseWriter, r *http.Request, screen string) {
	name := r.PathValue("name")
	if name != "" && !apps.ValidPic(name) {
		fail(w, http.StatusNotFound, "not found")
		return
	}
	apps.RemovePic(s.m.ScreenDir(screen), name)
	s.m.Reload(screen)
	s.listPics(w, r, screen)
}

// preview streams the panel's picture over a WebSocket, one binary message
// per frame (see device.Subscribe).
func preview(w http.ResponseWriter, r *http.Request, d *device.Device) {
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer conn.CloseNow()
	ctx := conn.CloseRead(r.Context())
	frames, cancel := d.Subscribe()
	defer cancel()
	for {
		select {
		case <-ctx.Done():
			return
		case frame := <-frames:
			wctx, done := context.WithTimeout(ctx, 5*time.Second)
			err := conn.Write(wctx, websocket.MessageBinary, frame)
			done()
			if err != nil {
				return
			}
		}
	}
}
