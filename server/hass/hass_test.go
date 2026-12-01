package hass

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// fake is a Home Assistant with one media player and one calendar.
type fake struct {
	t      *testing.T
	mu     sync.Mutex
	conns  []*websocket.Conn
	events string // what the calendar returns
	todos  string // the items todo.home returns
	lists  int    // times todo.home was fetched
	asked  int    // pictures served
}

func (f *fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/api/websocket" {
		f.socket(w, r)
		return
	}
	if r.Header.Get("Authorization") != "Bearer secret" {
		http.Error(w, "no", http.StatusUnauthorized)
		return
	}
	switch r.URL.Path {
	case "/api/media_player_proxy/media_player.hifi":
		f.mu.Lock()
		f.asked++
		f.mu.Unlock()
		img := image.NewRGBA(image.Rect(0, 0, 4, 4))
		img.Set(1, 1, color.RGBA{255, 0, 0, 255})
		png.Encode(w, img)
	case "/api/calendars/calendar.home":
		if r.URL.Query().Get("start") == "" || r.URL.Query().Get("end") == "" {
			http.Error(w, "no range", http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		w.Write([]byte(f.events))
	case "/api/services/todo/get_items":
		var body struct {
			Entity string   `json:"entity_id"`
			Status []string `json:"status"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		if r.Method != "POST" || !r.URL.Query().Has("return_response") || body.Entity != "todo.home" ||
			len(body.Status) != 1 || body.Status[0] != "needs_action" {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		f.lists++
		w.Write([]byte(`{"changed_states":[],"service_response":{"todo.home":{"items":` + f.todos + `}}}`))
	default:
		http.NotFound(w, r)
	}
}

func (f *fake) socket(w http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer conn.CloseNow()
	ctx := r.Context()
	send := func(text string) { conn.Write(ctx, websocket.MessageText, []byte(text)) }
	send(`{"type":"auth_required"}`)
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return
		}
		var m struct {
			ID    int
			Type  string
			Token string `json:"access_token"`
		}
		json.Unmarshal(data, &m)
		switch m.Type {
		case "auth":
			if m.Token != "secret" {
				send(`{"type":"auth_invalid","message":"Invalid access token"}`)
				return
			}
			send(`{"type":"auth_ok"}`)
		case "subscribe_events":
			send(`{"id":1,"type":"result","success":true,"result":null}`)
			f.mu.Lock()
			f.conns = append(f.conns, conn)
			f.mu.Unlock()
		case "get_states":
			send(`{"id":2,"type":"result","success":true,"result":[
				{"entity_id":"media_player.hifi","state":"paused","attributes":{"media_title":"Song"}},
				{"entity_id":"sensor.gone","state":"1","attributes":{}}]}`)
		}
	}
}

// change sends a state change to every connected client.
func (f *fake) change(entity, newState string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, conn := range f.conns {
		conn.Write(context.Background(), websocket.MessageText, []byte(
			`{"id":1,"type":"event","event":{"event_type":"state_changed","data":{"entity_id":"`+entity+`","new_state":`+newState+`}}}`))
	}
}

func (f *fake) hangUp() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, conn := range f.conns {
		conn.CloseNow()
	}
	f.conns = nil
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("never happened: " + what)
		}
	}
}

func start(t *testing.T, f *fake, token string) *Client {
	t.Helper()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	c, err := dial(srv.URL+"/", token, 20*time.Millisecond, 20*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c
}

func TestStates(t *testing.T) {
	f := &fake{t: t}
	c := start(t, f, "secret")
	if _, ok := c.Entity("media_player.hifi"); ok {
		t.Error("an entity was known before connecting")
	}
	state := func(id string) string {
		e, ok := c.Entity(id)
		if !ok {
			return "(unknown)"
		}
		return e.State + " " + e.Text("media_title")
	}
	eventually(t, "initial states", func() bool { return state("media_player.hifi") == "paused Song" })
	if c.Problem() != "" {
		t.Errorf("problem %q while connected", c.Problem())
	}

	f.change("media_player.hifi", `{"entity_id":"media_player.hifi","state":"playing","attributes":{"media_title":"Other"}}`)
	eventually(t, "a change", func() bool { return state("media_player.hifi") == "playing Other" })
	f.change("sensor.gone", "null")
	eventually(t, "a removal", func() bool { return state("sensor.gone") == "(unknown)" })

	// Nothing is reported while the connection is down, and it comes back.
	f.hangUp()
	eventually(t, "noticing the lost connection", func() bool { return c.Problem() != "" })
	if _, ok := c.Entity("media_player.hifi"); ok {
		t.Error("a stale state was reported")
	}
	eventually(t, "reconnecting", func() bool { return state("media_player.hifi") == "paused Song" })
}

func TestBadToken(t *testing.T) {
	c := start(t, &fake{t: t}, "wrong")
	eventually(t, "the refusal", func() bool { return bytes.Contains([]byte(c.Problem()), []byte("token was refused")) })
}

func TestImagesAndEvents(t *testing.T) {
	f := &fake{t: t, events: `[
		{"summary":"Later","start":{"dateTime":"2026-11-25T15:00:00+01:00"},"end":{"dateTime":"2026-11-25T16:00:00+01:00"},"location":"Town"},
		{"summary":"Holiday","start":{"date":"2026-11-25"},"end":{"date":"2026-11-26"}},
		{"summary":"Sooner","start":{"dateTime":"2026-11-25T09:00:00+01:00"},"end":{"dateTime":"2026-11-25T10:00:00+01:00"}}]`}
	c := start(t, f, "secret")

	const art = "/api/media_player_proxy/media_player.hifi?token=abc&cache=1"
	if c.Image(art) != nil {
		t.Error("a picture was ready before it was fetched")
	}
	eventually(t, "the picture", func() bool { return c.Image(art) != nil })
	if r, _, _, _ := c.Image(art).At(1, 1).RGBA(); r != 0xFFFF {
		t.Error("the picture is not the one served")
	}
	c.Image(art)
	f.mu.Lock()
	if f.asked != 1 {
		t.Errorf("picture fetched %d times", f.asked)
	}
	f.mu.Unlock()
	if c.Image("") != nil || c.Image("/api/nope") != nil {
		t.Error("a picture from nowhere")
	}

	if c.Events("calendar.home") != nil {
		t.Error("events were ready before they were fetched")
	}
	eventually(t, "the events", func() bool { return len(c.Events("calendar.home")) == 3 })
	events := c.Events("calendar.home")
	if !events[0].AllDay || events[1].Summary != "Sooner" || events[2].Summary != "Later" || events[2].Location != "Town" ||
		events[2].End.Sub(events[2].Start) != time.Hour {
		t.Errorf("events %+v", events)
	}
}

func TestTodos(t *testing.T) {
	f := &fake{t: t, todos: `[
		{"summary":"Buy milk","uid":"1","status":"needs_action","due":"2026-11-25"},
		{"summary":"Call","uid":"2","status":"needs_action","due":"2026-11-25T10:00:00+01:00","description":"about the heating"},
		{"summary":"Someday","uid":"3","status":"needs_action"},
		{"summary":"Done","uid":"4","status":"completed","due":"2026-11-25"}]`}
	c := start(t, f, "secret")

	if c.Todos("todo.home") != nil {
		t.Error("items were ready before they were fetched")
	}
	eventually(t, "the items", func() bool { return len(c.Todos("todo.home")) == 3 })
	todos := c.Todos("todo.home")
	milk, call, someday := todos[0], todos[1], todos[2]
	if milk.Summary != "Buy milk" || !milk.AllDay || milk.Due.Format(time.DateOnly) != "2026-11-25" || milk.Due.Hour() != 0 {
		t.Errorf("milk %+v", milk)
	}
	if call.AllDay || !call.Due.Equal(time.Date(2026, 11, 25, 9, 0, 0, 0, time.UTC)) {
		t.Errorf("call %+v", call)
	}
	if !someday.Due.IsZero() {
		t.Errorf("someday %+v", someday)
	}

	// Ticking one off changes the list's count, and it is fetched again
	// at once rather than in a few minutes.
	f.mu.Lock()
	fetched := f.lists
	f.todos = `[{"summary":"Call","uid":"2","status":"needs_action"}]`
	f.mu.Unlock()
	time.Sleep(100 * time.Millisecond)
	f.mu.Lock()
	if f.lists != fetched {
		t.Error("fetched again with nothing changed")
	}
	f.mu.Unlock()
	f.change("todo.home", `{"entity_id":"todo.home","state":"1","attributes":{}}`)
	eventually(t, "the list fetched again", func() bool { return len(c.Todos("todo.home")) == 1 })
}
