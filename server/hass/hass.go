// Package hass keeps a copy of what Home Assistant knows: every entity's
// state, kept current over its WebSocket API, and the pictures, calendar
// events and to-do lists that apps ask for.
package hass

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif" // album art and camera pictures come in any of these
	_ "image/jpeg"
	_ "image/png"
	"io"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	_ "golang.org/x/image/webp"

	"github.com/gouthamve/interstate75/server/apps"
)

const (
	maxImages    = 16
	maxImageSize = 20 << 20 // bytes
	imageRetry   = 30 * time.Second
	feedEvery    = 2 * time.Minute  // calendars and to-do lists are fetched again
	feedStale    = 15 * time.Minute // what is this old is not shown
	feedIdle     = 10 * time.Minute // what nobody asks about is dropped
	eventsAhead  = 24 * time.Hour
)

type picture struct {
	img     image.Image // nil while fetching, or if it could not be fetched
	fetched time.Time   // zero while fetching
	used    time.Time
}

// feed is a calendar or a to-do list that apps ask about.
type feed struct {
	kind, id string // kind is calendarFeed or todoFeed
	items    any    // []apps.Event or []apps.Todo
	seen     string // the entity's state when it was last fetched
	fetched  time.Time
	tried    time.Time
	asked    time.Time
}

const (
	calendarFeed = "calendar"
	todoFeed     = "todo"
)

// Client is a connection to one Home Assistant. It implements apps.Sources.
type Client struct {
	base  *url.URL
	token string
	http  *http.Client
	stop  context.CancelFunc

	retry time.Duration // before reconnecting, doubling up to 30 times this
	poll  time.Duration // between checks for feeds that are due

	mu        sync.Mutex
	connected bool
	problem   string
	states    map[string]apps.Entity
	pictures  map[string]*picture
	feeds     map[string]*feed // by kind and id
}

// New connects to the Home Assistant at base (such as
// http://homeassistant.local:8123) with a long-lived access token, and
// keeps reconnecting until Close.
func New(base, token string) (*Client, error) {
	return dial(base, token, 2*time.Second, 5*time.Second)
}

// dial is New with the waits between connection attempts and between
// looks at the feeds, which tests shorten.
func dial(base, token string, retry, poll time.Duration) (*Client, error) {
	u, err := url.Parse(strings.TrimRight(base, "/"))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("%q is not an address like http://homeassistant.local:8123", base)
	}
	ctx, stop := context.WithCancel(context.Background())
	c := &Client{
		base: u, token: token, stop: stop,
		http:  &http.Client{Timeout: 20 * time.Second},
		retry: retry, poll: poll,
		problem:  "connecting",
		pictures: map[string]*picture{}, feeds: map[string]*feed{},
	}
	go c.run(ctx)
	go c.pollFeeds(ctx)
	return c, nil
}

func (c *Client) Close() { c.stop() }

// Problem says why Home Assistant cannot be used right now, or "" if it can.
func (c *Client) Problem() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.problem
}

func (c *Client) run(ctx context.Context) {
	wait := c.retry
	for ctx.Err() == nil {
		began := time.Now()
		err := c.session(ctx)
		if ctx.Err() != nil {
			return
		}
		c.mu.Lock()
		changed := c.problem != err.Error()
		c.connected, c.problem = false, err.Error()
		c.mu.Unlock()
		if changed {
			log.Print("home assistant: ", err)
		}
		if time.Since(began) > time.Minute {
			wait = c.retry
		}
		select {
		case <-ctx.Done():
		case <-time.After(wait):
		}
		wait = min(wait*2, 30*c.retry)
	}
}

type message struct {
	ID      int             `json:"id"`
	Type    string          `json:"type"`
	Message string          `json:"message"`
	Success *bool           `json:"success"`
	Result  json.RawMessage `json:"result"`
	Error   struct {
		Message string `json:"message"`
	} `json:"error"`
	Event struct {
		Data struct {
			EntityID string `json:"entity_id"`
			NewState *state `json:"new_state"`
		} `json:"data"`
	} `json:"event"`
}

type state struct {
	EntityID   string         `json:"entity_id"`
	State      string         `json:"state"`
	Attributes map[string]any `json:"attributes"`
}

// session follows Home Assistant's states over one WebSocket connection
// until it fails.
func (c *Client) session(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ws := *c.base
	ws.Scheme = map[string]string{"http": "ws", "https": "wss"}[ws.Scheme]
	ws.Path += "/api/websocket"
	dialCtx, dialled := context.WithTimeout(ctx, 15*time.Second)
	conn, _, err := websocket.Dial(dialCtx, ws.String(), nil)
	dialled()
	if err != nil {
		return fmt.Errorf("cannot connect to %s: %w", c.base, err)
	}
	defer conn.CloseNow()
	conn.SetReadLimit(256 << 20) // the list of every state is large

	read := func() (message, error) {
		var m message
		_, data, err := conn.Read(ctx)
		if err == nil {
			err = json.Unmarshal(data, &m)
		}
		return m, err
	}
	write := func(v any) error {
		data, _ := json.Marshal(v)
		wctx, done := context.WithTimeout(ctx, 10*time.Second)
		defer done()
		return conn.Write(wctx, websocket.MessageText, data)
	}

	if m, err := read(); err != nil || m.Type != "auth_required" {
		return fmt.Errorf("unexpected greeting %q: %v", m.Type, err)
	}
	if err := write(map[string]string{"type": "auth", "access_token": c.token}); err != nil {
		return err
	}
	if m, err := read(); err != nil {
		return err
	} else if m.Type != "auth_ok" {
		return fmt.Errorf("the access token was refused: %s", m.Message)
	}
	// Changes are subscribed to before the states are fetched, so none
	// can fall between the two.
	const subscription, fetch = 1, 2
	if err := write(map[string]any{"id": subscription, "type": "subscribe_events", "event_type": "state_changed"}); err != nil {
		return err
	}
	if err := write(map[string]any{"id": fetch, "type": "get_states"}); err != nil {
		return err
	}

	// A connection that dies silently is noticed by the ping failing.
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(30 * time.Second):
			}
			pingCtx, done := context.WithTimeout(ctx, 15*time.Second)
			err := conn.Ping(pingCtx)
			done()
			if err != nil {
				cancel()
				return
			}
		}
	}()

	var early []state // changes that arrived before the full list
	for {
		m, err := read()
		if err != nil {
			return fmt.Errorf("connection lost: %w", err)
		}
		switch {
		case m.Type == "result" && m.Success != nil && !*m.Success:
			return fmt.Errorf("request %d refused: %s", m.ID, m.Error.Message)
		case m.Type == "result" && m.ID == fetch:
			var all []state
			if err := json.Unmarshal(m.Result, &all); err != nil {
				return err
			}
			states := make(map[string]apps.Entity, len(all))
			for _, s := range append(all, early...) {
				states[s.EntityID] = apps.Entity{State: s.State, Attrs: s.Attributes}
			}
			c.mu.Lock()
			c.states, c.connected, c.problem = states, true, ""
			c.mu.Unlock()
			log.Printf("home assistant: connected to %s, %d entities", c.base, len(states))
		case m.Type == "event" && m.Event.Data.EntityID != "":
			c.mu.Lock()
			switch s := m.Event.Data.NewState; {
			case !c.connected && s != nil:
				early = append(early, *s)
			case s == nil:
				delete(c.states, m.Event.Data.EntityID)
			case c.connected:
				c.states[s.EntityID] = apps.Entity{State: s.State, Attrs: s.Attributes}
			}
			c.mu.Unlock()
		}
	}
}

func (c *Client) Entity(id string) (apps.Entity, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.states[id]
	return e, ok && c.connected
}

// get fetches a Home Assistant path, or a full URL. The token is sent only
// to Home Assistant itself.
func (c *Client) get(ctx context.Context, ref string) ([]byte, error) {
	return c.request(ctx, "GET", ref, nil)
}

// request is get with any method, and a JSON body if one is given.
func (c *Client) request(ctx context.Context, method, ref string, body []byte) ([]byte, error) {
	u, err := c.base.Parse(ref)
	if err != nil {
		return nil, err
	}
	if !strings.HasPrefix(ref, "http://") && !strings.HasPrefix(ref, "https://") {
		u.Path = c.base.Path + u.Path
	}
	var content io.Reader
	if body != nil {
		content = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), content)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if u.Scheme == c.base.Scheme && u.Host == c.base.Host {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	res, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", u.Path, res.Status)
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, maxImageSize+1))
	if err == nil && len(data) > maxImageSize {
		err = errors.New("too large")
	}
	return data, err
}

func (c *Client) Image(ref string) image.Image {
	if ref == "" {
		return nil
	}
	now := time.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.pictures[ref]
	if p != nil && (p.img != nil || p.fetched.IsZero() || now.Sub(p.fetched) < imageRetry) {
		p.used = now
		return p.img
	}
	if p == nil && len(c.pictures) >= maxImages {
		oldest := ""
		for key, other := range c.pictures {
			if oldest == "" || other.used.Before(c.pictures[oldest].used) {
				oldest = key
			}
		}
		delete(c.pictures, oldest)
	}
	p = &picture{used: now}
	c.pictures[ref] = p
	go func() {
		var img image.Image
		data, err := c.get(context.Background(), ref)
		if err == nil {
			img, err = decode(data)
		}
		if err != nil {
			log.Printf("home assistant: picture %s: %v", strings.SplitN(ref, "?", 2)[0], err)
		}
		c.mu.Lock()
		p.img, p.fetched = img, time.Now()
		c.mu.Unlock()
	}()
	return nil
}

func decode(data []byte) (image.Image, error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if cfg.Width*cfg.Height > 40_000_000 {
		return nil, errors.New("too many pixels")
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	return img, err
}

func (c *Client) Events(id string) []apps.Event {
	events, _ := c.cached(calendarFeed, id).([]apps.Event)
	return events
}

func (c *Client) Todos(id string) []apps.Todo {
	todos, _ := c.cached(todoFeed, id).([]apps.Todo)
	return todos
}

// cached is what was last fetched of a feed, or nil if that is too old or
// it has not been fetched yet; asking keeps the feed being fetched.
func (c *Client) cached(kind, id string) any {
	now := time.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	key := kind + " " + id
	fd := c.feeds[key]
	if fd == nil {
		fd = &feed{kind: kind, id: id}
		c.feeds[key] = fd
	}
	fd.asked = now
	if now.Sub(fd.fetched) > feedStale {
		return nil
	}
	return fd.items
}

// pollFeeds keeps the feeds apps ask about fresh: every few minutes, and
// as soon as the entity's state changes (a to-do list's is how many items
// are open, so ticking one off shows at once).
func (c *Client) pollFeeds(ctx context.Context) {
	for {
		now := time.Now()
		var due []*feed
		c.mu.Lock()
		for key, fd := range c.feeds {
			state := c.states[fd.id].State
			switch {
			case now.Sub(fd.asked) > feedIdle:
				delete(c.feeds, key)
			case fd.tried.IsZero() || now.Sub(fd.tried) >= feedEvery || state != fd.seen:
				fd.tried, fd.seen = now, state
				due = append(due, fd)
			}
		}
		c.mu.Unlock()
		for _, fd := range due {
			var items any
			var err error
			if fd.kind == todoFeed {
				items, err = c.fetchTodos(ctx, fd.id)
			} else {
				items, err = c.fetchEvents(ctx, fd.id, now)
			}
			if err != nil {
				log.Printf("home assistant: %s: %v", fd.id, err)
				continue
			}
			c.mu.Lock()
			fd.items, fd.fetched = items, now
			c.mu.Unlock()
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(c.poll):
		}
	}
}

// when is a calendar time: dateTime for a timed event, date for a whole day.
type when struct {
	DateTime string `json:"dateTime"`
	Date     string `json:"date"`
}

func (w when) time() (t time.Time, allDay bool, err error) {
	if w.DateTime != "" {
		t, err = time.Parse(time.RFC3339, w.DateTime)
		return t, false, err
	}
	t, err = time.ParseInLocation(time.DateOnly, w.Date, time.Local)
	return t, true, err
}

func (c *Client) fetchEvents(ctx context.Context, id string, now time.Time) ([]apps.Event, error) {
	query := url.Values{
		"start": {now.Add(-time.Hour).UTC().Format(time.RFC3339)},
		"end":   {now.Add(eventsAhead).UTC().Format(time.RFC3339)},
	}
	data, err := c.get(ctx, "/api/calendars/"+url.PathEscape(id)+"?"+query.Encode())
	if err != nil {
		return nil, err
	}
	var raw []struct {
		Summary  string `json:"summary"`
		Location string `json:"location"`
		Start    when   `json:"start"`
		End      when   `json:"end"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	events := []apps.Event{}
	for _, r := range raw {
		start, allDay, err := r.Start.time()
		if err != nil {
			continue
		}
		end, _, _ := r.End.time()
		events = append(events, apps.Event{Start: start, End: end, AllDay: allDay, Summary: r.Summary, Location: r.Location})
	}
	slices.SortFunc(events, func(a, b apps.Event) int { return a.Start.Compare(b.Start) })
	return events, nil
}

// fetchTodos asks for a to-do list's open items.
func (c *Client) fetchTodos(ctx context.Context, id string) ([]apps.Todo, error) {
	body, _ := json.Marshal(map[string]any{"entity_id": id, "status": []string{"needs_action"}})
	data, err := c.request(ctx, "POST", "/api/services/todo/get_items?return_response", body)
	if err != nil {
		return nil, err
	}
	var reply struct {
		Response map[string]struct {
			Items []struct {
				Summary string `json:"summary"`
				Status  string `json:"status"`
				Due     string `json:"due"`
			} `json:"items"`
		} `json:"service_response"`
	}
	if err := json.Unmarshal(data, &reply); err != nil {
		return nil, err
	}
	list, ok := reply.Response[id]
	if !ok {
		return nil, errors.New("not a to-do list")
	}
	todos := []apps.Todo{}
	for _, item := range list.Items {
		if item.Status == "completed" {
			continue
		}
		todo := apps.Todo{Summary: item.Summary}
		due := when{Date: item.Due} // a day, or a time
		if len(item.Due) > len(time.DateOnly) {
			due = when{DateTime: item.Due}
		}
		if t, allDay, err := due.time(); err == nil && item.Due != "" {
			todo.Due, todo.AllDay = t, allDay
		}
		todos = append(todos, todo)
	}
	return todos, nil
}
