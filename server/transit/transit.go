// Package transit plans public transport journeys in Berlin and
// Brandenburg with the public VBB API (v6.vbb.transport.rest), finds
// departures from stops with Transitous (api.transitous.org), and
// remembers both so that apps can ask every frame.
package transit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gouthamve/interstate75/server/apps"
)

// Base is the API the server asks for journeys.
const Base = "https://v6.vbb.transport.rest"

// userAgent names the server to the APIs, as Transitous asks.
const userAgent = "i75d (+https://github.com/gouthamve/interstate75)"

const (
	// Journeys are looked up again a tenth of the time before they are
	// needed after the last look, within these bounds: rarely for this
	// evening's, every minute for one about to leave.
	minEvery  = time.Minute
	maxEvery  = 15 * time.Minute
	idle      = 10 * time.Minute // journeys nobody asks about are dropped
	placeLife = 24 * time.Hour   // before a place is looked up again
	placeWait = 10 * time.Minute // before one that was not found is
	maxPlaces = 64
)

// place is somewhere journeys start or end.
type place struct {
	stop     string // a stop's id, or "" for anywhere else
	lat, lon float64
	label    string
	err      error
	at       time.Time
}

type trip struct {
	journeys []apps.Journey
	tried    time.Time
	asked    time.Time
	fetching bool
}

// Planner implements apps.Planner.
type Planner struct {
	base  string // for journeys
	stops string // for departures
	http  *http.Client
	now   func() time.Time

	mu     sync.Mutex
	places map[string]place
	trips  map[string]*trip
	boards map[string]*board
}

func New() *Planner { return newPlanner(Base, Transitous, time.Now) }

func newPlanner(base, stops string, now func() time.Time) *Planner {
	return &Planner{
		base: base, stops: stops, now: now, http: &http.Client{Timeout: 30 * time.Second},
		places: map[string]place{}, trips: map[string]*trip{}, boards: map[string]*board{},
	}
}

func (p *Planner) Journeys(from, to string, by time.Time) []apps.Journey {
	from, to = strings.TrimSpace(from), strings.TrimSpace(to)
	key := from + "\x00" + to + "\x00" + by.UTC().Format(time.RFC3339)
	now := p.now()
	p.mu.Lock()
	defer p.mu.Unlock()
	t := p.trips[key]
	if t == nil {
		t = &trip{}
		p.trips[key] = t
	}
	t.asked = now
	every := min(max(by.Sub(now)/10, minEvery), maxEvery)
	if !t.fetching && now.Sub(t.tried) >= every {
		t.fetching, t.tried = true, now
		go p.fetch(key, from, to, by)
	}
	return t.journeys
}

func (p *Planner) fetch(key, from, to string, by time.Time) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	journeys, err := p.plan(ctx, from, to, by)
	if err != nil {
		log.Printf("journey to %q not planned: %v", to, err)
	}
	now := p.now()
	p.mu.Lock()
	defer p.mu.Unlock()
	if t := p.trips[key]; t != nil {
		t.fetching = false
		if err == nil {
			t.journeys = journeys
		}
	}
	for k, t := range p.trips {
		if !t.fetching && now.Sub(t.asked) > idle {
			delete(p.trips, k)
		}
	}
}

// plan asks for the last journeys that arrive by the given time, and if
// they have all left, for the next ones whenever they arrive.
func (p *Planner) plan(ctx context.Context, from, to string, by time.Time) ([]apps.Journey, error) {
	a, err := p.locate(ctx, from)
	if err != nil {
		return nil, fmt.Errorf("from %q: %w", from, err)
	}
	b, err := p.locate(ctx, to)
	if err != nil {
		return nil, err
	}
	query := url.Values{"stopovers": {"false"}, "remarks": {"false"}, "polylines": {"false"}}
	a.add(query, "from")
	b.add(query, "to")

	query.Set("arrival", by.Format(time.RFC3339))
	query.Set("results", "4")
	journeys, err := p.journeys(ctx, query)
	if err != nil {
		return nil, err
	}
	now := p.now()
	for _, j := range journeys {
		if j.Leave.After(now) {
			return journeys, nil
		}
	}
	query.Del("arrival")
	query.Set("departure", now.Format(time.RFC3339))
	query.Set("results", "3")
	return p.journeys(ctx, query)
}

func (pl place) add(query url.Values, end string) {
	if pl.stop != "" {
		query.Set(end, pl.stop)
		return
	}
	query.Set(end+".latitude", strconv.FormatFloat(pl.lat, 'f', 6, 64))
	query.Set(end+".longitude", strconv.FormatFloat(pl.lon, 'f', 6, 64))
	query.Set(end+".address", pl.label)
}

// locate finds the place a name or address means: whatever the API's
// search puts first.
func (p *Planner) locate(ctx context.Context, name string) (place, error) {
	now := p.now()
	if known, ok := p.remembered(name, now); ok {
		return known, known.err
	}

	var found []struct {
		Type     string  `json:"type"`
		ID       string  `json:"id"`
		Name     string  `json:"name"`
		Address  string  `json:"address"`
		Lat      float64 `json:"latitude"`
		Lon      float64 `json:"longitude"`
		Location struct {
			Lat float64 `json:"latitude"`
			Lon float64 `json:"longitude"`
		} `json:"location"`
	}
	pl := place{at: now}
	err := p.get(ctx, p.base, "/locations", url.Values{"query": {name}, "results": {"1"}}, &found)
	switch {
	case err != nil:
		return place{}, err // not remembered: the network may be back at once
	case len(found) == 0:
		pl.err = errors.New("no such place is known to the journey planner")
	case found[0].Type == "stop" || found[0].Type == "station":
		pl.stop, pl.label = found[0].ID, found[0].Name
	default:
		pl.lat, pl.lon, pl.label = found[0].Lat, found[0].Lon, found[0].Address
		if pl.label == "" {
			pl.label = found[0].Name
		}
	}
	if pl.err == nil && pl.label != "" {
		log.Printf("journeys: %q is taken to be %s", name, pl.label)
	}
	p.remember(name, pl)
	return pl, pl.err
}

// remembered is the place a name was last found to be, if that is recent
// enough to go on.
func (p *Planner) remembered(key string, now time.Time) (place, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	known, ok := p.places[key]
	return known, ok && (known.err == nil && now.Sub(known.at) < placeLife || known.err != nil && now.Sub(known.at) < placeWait)
}

func (p *Planner) remember(key string, pl place) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.places) >= maxPlaces {
		clear(p.places)
	}
	p.places[key] = pl
}

// The colours of lines the API gives none for, by kind of transport.
var productColours = map[string]uint32{
	"suburban": 0x008D4F, "subway": 0x2864A6, "tram": 0xD82020, "bus": 0xA5027D,
	"ferry": 0x0080BA, "express": 0x4D4D4D, "regional": 0xF01414,
}

// colour reads "#rgb" or "#rrggbb".
func colour(s string, otherwise uint32) uint32 {
	s = strings.TrimPrefix(s, "#")
	if len(s) == 3 {
		s = string([]byte{s[0], s[0], s[1], s[1], s[2], s[2]})
	}
	if v, err := strconv.ParseUint(s, 16, 32); err == nil && len(s) == 6 {
		return uint32(v)
	}
	return otherwise
}

func (p *Planner) journeys(ctx context.Context, query url.Values) ([]apps.Journey, error) {
	var reply struct {
		Journeys []struct {
			Legs []struct {
				Departure        *time.Time `json:"departure"`
				PlannedDeparture *time.Time `json:"plannedDeparture"`
				Arrival          *time.Time `json:"arrival"`
				PlannedArrival   *time.Time `json:"plannedArrival"`
				Walking          bool       `json:"walking"`
				Cancelled        bool       `json:"cancelled"`
				Direction        string     `json:"direction"`
				Origin           struct {
					Name string `json:"name"`
				} `json:"origin"`
				Line *struct {
					Name    string `json:"name"`
					Product string `json:"product"`
					Colour  struct {
						Fg string `json:"fg"`
						Bg string `json:"bg"`
					} `json:"color"`
				} `json:"line"`
			} `json:"legs"`
		} `json:"journeys"`
	}
	if err := p.get(ctx, p.base, "/journeys", query, &reply); err != nil {
		return nil, err
	}
	var out []apps.Journey
journeys:
	for _, j := range reply.Journeys {
		var journey apps.Journey
		for i, leg := range j.Legs {
			depart, arrive := leg.Departure, leg.Arrival
			if depart == nil {
				depart = leg.PlannedDeparture
			}
			if arrive == nil {
				arrive = leg.PlannedArrival
			}
			if leg.Cancelled || depart == nil || arrive == nil {
				continue journeys
			}
			if i == 0 {
				journey.Leave = *depart
			}
			journey.Arrive = *arrive
			if leg.Walking || leg.Line == nil {
				continue
			}
			fallback, known := productColours[leg.Line.Product]
			if !known {
				fallback = 0x5A5A5A
			}
			journey.Rides = append(journey.Rides, apps.Ride{
				Line: strings.ReplaceAll(leg.Line.Name, " ", ""), Direction: leg.Direction, From: leg.Origin.Name, Depart: *depart,
				Colour: colour(leg.Line.Colour.Bg, fallback),
				Text:   colour(leg.Line.Colour.Fg, 0xFFFFFF),
			})
		}
		if !journey.Leave.IsZero() {
			out = append(out, journey)
		}
	}
	sort.SliceStable(out, func(i, k int) bool { return out[i].Leave.Before(out[k].Leave) })
	return out, nil
}

func (p *Planner) get(ctx context.Context, base, path string, query url.Values, into any) error {
	req, err := http.NewRequestWithContext(ctx, "GET", base+path+"?"+query.Encode(), nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", userAgent)
	res, err := p.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil {
		return err
	}
	if res.StatusCode != http.StatusOK {
		var problem struct {
			Message string `json:"message"`
			Error   string `json:"error"`
		}
		json.Unmarshal(data, &problem)
		return fmt.Errorf("%s: %s %s", path, res.Status, problem.Message+problem.Error)
	}
	return json.Unmarshal(data, into)
}
