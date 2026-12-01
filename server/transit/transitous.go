package transit

import (
	"context"
	"errors"
	"log"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gouthamve/interstate75/server/apps"
)

// Transitous is the API the server asks for departures. Its terms ask for
// a User-Agent that says who is asking, and for credit to its sources.
const Transitous = "https://api.transitous.org"

// boardEvery is how often a stop's departures are looked up again while
// they are being shown. The minutes are counted from the times given, so
// this only needs to be often enough to catch delays.
const boardEvery = 2 * time.Minute

// board is what leaves a stop.
type board struct {
	departures []apps.Departure
	tried      time.Time
	asked      time.Time
	fetching   bool
}

func (p *Planner) Departures(stop string, within time.Duration) []apps.Departure {
	stop = strings.TrimSpace(stop)
	key := stop + "\x00" + within.String()
	now := p.now()
	p.mu.Lock()
	defer p.mu.Unlock()
	b := p.boards[key]
	if b == nil {
		b = &board{}
		p.boards[key] = b
	}
	b.asked = now
	if !b.fetching && (b.tried.IsZero() || now.Sub(b.tried) >= boardEvery) {
		b.fetching, b.tried = true, now
		go p.fetchBoard(key, stop, within)
	}
	return b.departures
}

func (p *Planner) fetchBoard(key, stop string, within time.Duration) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	departures, err := p.stopTimes(ctx, stop, within)
	if err != nil {
		log.Printf("departures from %q not found: %v", stop, err)
	}
	now := p.now()
	p.mu.Lock()
	defer p.mu.Unlock()
	if b := p.boards[key]; b != nil {
		b.fetching = false
		if err == nil {
			b.departures = departures
		}
	}
	for k, b := range p.boards {
		if !b.fetching && now.Sub(b.asked) > idle {
			delete(p.boards, k)
		}
	}
}

// stopID finds the stop a name means: whatever Transitous's search puts
// first. Something that already looks like a stop id is taken as one.
func (p *Planner) stopID(ctx context.Context, name string) (string, error) {
	if strings.Contains(name, ":") {
		return name, nil
	}
	key := "transitous\x00" + name
	now := p.now()
	if known, ok := p.remembered(key, now); ok {
		return known.stop, known.err
	}
	var found []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	err := p.get(ctx, p.stops, "/api/v1/geocode", url.Values{"text": {name}, "type": {"STOP"}, "numResults": {"1"}}, &found)
	if err != nil {
		return "", err // not remembered: the network may be back at once
	}
	pl := place{at: now}
	if len(found) == 0 || found[0].ID == "" {
		pl.err = errors.New("no such stop is known to Transitous")
	} else {
		pl.stop, pl.label = found[0].ID, found[0].Name
		log.Printf("departures: %q is taken to be %s (%s)", name, pl.label, pl.stop)
	}
	p.remember(key, pl)
	return pl.stop, pl.err
}

// The kinds of transport Transitous names, as productColours knows them.
var modeProducts = map[string]string{
	"TRAM": "tram", "SUBWAY": "subway", "SUBURBAN": "suburban", "METRO": "suburban", "BUS": "bus", "FERRY": "ferry",
	"REGIONAL_RAIL": "regional", "REGIONAL_FAST_RAIL": "regional", "HIGHSPEED_RAIL": "express", "LONG_DISTANCE": "express",
}

func (p *Planner) stopTimes(ctx context.Context, stop string, within time.Duration) ([]apps.Departure, error) {
	id, err := p.stopID(ctx, stop)
	if err != nil {
		return nil, err
	}
	var reply struct {
		StopTimes []struct {
			Place struct {
				StopID             string     `json:"stopId"`
				Departure          *time.Time `json:"departure"`
				ScheduledDeparture *time.Time `json:"scheduledDeparture"`
				Cancelled          bool       `json:"cancelled"`
			} `json:"place"`
			TripTo struct {
				StopID string `json:"stopId"`
			} `json:"tripTo"`
			Mode              string `json:"mode"`
			Headsign          string `json:"headsign"`
			RouteShortName    string `json:"routeShortName"`
			DisplayName       string `json:"displayName"`
			RouteColour       string `json:"routeColor"`
			RouteTextColour   string `json:"routeTextColor"`
			Cancelled         bool   `json:"cancelled"`
			TripCancelled     bool   `json:"tripCancelled"`
			PickupDropoffType string `json:"pickupDropoffType"`
		} `json:"stopTimes"`
	}
	query := url.Values{
		"stopId": {id}, "n": {"20"}, "window": {strconv.Itoa(int(within.Seconds()))},
		"withAlerts": {"false"},
	}
	if err := p.get(ctx, p.stops, "/api/v6/stoptimes", query, &reply); err != nil {
		return nil, err
	}
	var out []apps.Departure
	for _, st := range reply.StopTimes {
		at := st.Place.Departure
		if at == nil {
			at = st.Place.ScheduledDeparture
		}
		line := st.RouteShortName
		if line == "" {
			line = st.DisplayName
		}
		// A trip that ends here cannot be boarded.
		ends := st.TripTo.StopID != "" && st.TripTo.StopID == st.Place.StopID
		if at == nil || line == "" || ends || st.Cancelled || st.TripCancelled || st.Place.Cancelled || st.PickupDropoffType == "NOT_ALLOWED" {
			continue
		}
		fallback, known := productColours[modeProducts[st.Mode]]
		if !known {
			fallback = 0x5A5A5A
		}
		out = append(out, apps.Departure{
			Line: strings.ReplaceAll(line, " ", ""), Direction: st.Headsign, At: *at,
			Colour: colour(st.RouteColour, fallback),
			Text:   colour(st.RouteTextColour, 0xFFFFFF),
		})
	}
	sort.SliceStable(out, func(i, k int) bool { return out[i].At.Before(out[k].At) })
	return out, nil
}
