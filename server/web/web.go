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
	"github.com/gouthamve/interstate75/server/device"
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
	mux.HandleFunc("GET /api/apps", func(w http.ResponseWriter, r *http.Request) { reply(w, apps.All) })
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
	mux.HandleFunc("POST /api/devices/{id}/gif", s.device(s.gif))
	mux.HandleFunc("GET /api/devices/{id}/pics", s.device(listPics))
	mux.HandleFunc("POST /api/devices/{id}/pics", s.device(s.addPic))
	mux.HandleFunc("DELETE /api/devices/{id}/pics", s.device(s.removePics))
	mux.HandleFunc("GET /api/devices/{id}/pics/{name}", s.device(s.pic))
	mux.HandleFunc("DELETE /api/devices/{id}/pics/{name}", s.device(s.removePics))
	mux.HandleFunc("GET /api/devices/{id}/preview", s.device(preview))
	return mux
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
}

func describe(d *device.Device) description {
	cfg := d.Config()
	return description{cfg.State, cfg.ID, cfg.Name, cfg.W, cfg.H, cfg.Virtual, d.Stats()}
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

// upload reads a request body of at most apps.MaxUpload bytes.
func upload(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, apps.MaxUpload))
	if err != nil {
		fail(w, http.StatusRequestEntityTooLarge, "file too large")
		return nil, false
	}
	return data, true
}

func (s server) gif(w http.ResponseWriter, r *http.Request, d *device.Device) {
	data, ok := upload(w, r)
	if !ok {
		return
	}
	if err := apps.SaveAnim(d.Dir(), data); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	d.Update(map[string]any{"effect": "gif"})
	d.Reload()
	reply(w, describe(d))
}

func listPics(w http.ResponseWriter, r *http.Request, d *device.Device) {
	reply(w, map[string]any{"pics": apps.PicNames(d.Dir()), "max": apps.MaxPics})
}

func (s server) addPic(w http.ResponseWriter, r *http.Request, d *device.Device) {
	data, ok := upload(w, r)
	if !ok {
		return
	}
	if _, err := apps.AddPic(d.Dir(), data); errors.Is(err, apps.ErrFull) {
		fail(w, http.StatusInsufficientStorage, err.Error())
		return
	} else if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	d.Reload()
	listPics(w, r, d)
}

func (s server) pic(w http.ResponseWriter, r *http.Request, d *device.Device) {
	name := r.PathValue("name")
	if !apps.ValidPic(name) {
		fail(w, http.StatusNotFound, "not found")
		return
	}
	http.ServeFile(w, r, apps.PicPath(d.Dir(), name))
}

func (s server) removePics(w http.ResponseWriter, r *http.Request, d *device.Device) {
	name := r.PathValue("name")
	if name != "" && !apps.ValidPic(name) {
		fail(w, http.StatusNotFound, "not found")
		return
	}
	apps.RemovePic(d.Dir(), name)
	d.Reload()
	listPics(w, r, d)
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
