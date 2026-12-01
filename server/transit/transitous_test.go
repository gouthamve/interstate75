package transit

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/gouthamve/interstate75/server/apps"
)

// stopTime is a departure as Transitous writes it.
func stopTime(line, mode, colour, headsign string, in time.Duration, extra string) string {
	return fmt.Sprintf(`{"place": {"name": "S+U Warschauer Str. (Berlin)", "stopId": "de-VBB_de:11000:900120004::6",
		"departure": %q, "scheduledDeparture": %q, "cancelled": false},
		"mode": %q, "realTime": true, "headsign": %q, "routeShortName": %q, "displayName": %q,
		"tripTo": {"name": "Somewhere", "stopId": "de-VBB_de:11000:900000001::1"},
		"routeColor": %q, "cancelled": false, "tripCancelled": false, "pickupDropoffType": "NORMAL"%s}`,
		stamp(in), stamp(in-time.Minute), mode, headsign, line, line, colour, extra)
}

func TestDepartures(t *testing.T) {
	var mu sync.Mutex
	now := noon
	var asked []string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if ua := r.Header.Get("User-Agent"); ua != userAgent {
			t.Errorf("User-Agent %q", ua)
		}
		q := r.URL.Query()
		switch r.URL.Path {
		case "/api/v1/geocode":
			asked = append(asked, "geocode "+q.Get("text"))
			if q.Get("type") != "STOP" {
				t.Errorf("geocode asked for with %v", q)
			}
			switch q.Get("text") {
			case "Warschauer Str":
				fmt.Fprint(w, `[{"type": "STOP", "id": "de-VBB_de:11000:900120004", "name": "S+U Warschauer Str. (Berlin)"}]`)
			default:
				fmt.Fprint(w, `[]`)
			}
		case "/api/v6/stoptimes":
			asked = append(asked, "stoptimes "+q.Get("stopId")+" "+q.Get("window"))
			if q.Get("stopId") != "de-VBB_de:11000:900120004" {
				fmt.Fprint(w, `{"stopTimes": []}`)
				return
			}
			// Out of order, one cancelled, two ending here, and a bus
			// with no colour, no line number and no live time.
			fmt.Fprintf(w, `{"stopTimes": [%s, %s, %s, %s, %s, %s]}`,
				stopTime("S3", "SUBURBAN", "0066ad", "S Spandau Bhf (Berlin)", 9*time.Minute, `, "routeTextColor": "ffffff"`),
				stopTime("M10", "TRAM", "", "Hauptbahnhof", 4*time.Minute, ""),
				stopTime("M10", "TRAM", "", "Hauptbahnhof", 6*time.Minute, `, "tripCancelled": true`),
				stopTime("M10", "TRAM", "", "S+U Warschauer Str.", 7*time.Minute, `, "pickupDropoffType": "NOT_ALLOWED"`),
				stopTime("M10", "TRAM", "", "Fahrt endet hier", 7*time.Minute, `, "tripTo": {"name": "S+U Warschauer Str. (Berlin)", "stopId": "de-VBB_de:11000:900120004::6"}`),
				fmt.Sprintf(`{"place": {"name": "x", "scheduledDeparture": %q}, "mode": "BUS", "headsign": "Nowhere", "routeShortName": "", "displayName": "N 1"}`, stamp(8*time.Minute)))
		default:
			http.NotFound(w, r)
		}
	}))
	defer api.Close()
	p := newPlanner("", api.URL, func() time.Time { mu.Lock(); defer mu.Unlock(); return now })

	wait := func(stop string, want int) []apps.Departure {
		t.Helper()
		for range 200 {
			if got := p.Departures(stop, time.Hour); len(got) == want {
				return got
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatalf("never got %d departures from %s", want, stop)
		return nil
	}
	if got := p.Departures("Warschauer Str", time.Hour); got != nil {
		t.Fatalf("departures known before asking: %v", got)
	}
	got := wait("Warschauer Str", 3)
	want := []apps.Departure{
		{Line: "M10", Direction: "Hauptbahnhof", At: noon.Add(4 * time.Minute), Colour: 0xD82020, Text: 0xFFFFFF},
		{Line: "N1", Direction: "Nowhere", At: noon.Add(8 * time.Minute), Colour: 0xA5027D, Text: 0xFFFFFF},
		{Line: "S3", Direction: "S Spandau Bhf (Berlin)", At: noon.Add(9 * time.Minute), Colour: 0x0066AD, Text: 0xFFFFFF},
	}
	for i := range want {
		if g := got[i]; g.Line != want[i].Line || g.Direction != want[i].Direction || !g.At.Equal(want[i].At) || g.Colour != want[i].Colour || g.Text != want[i].Text {
			t.Errorf("departure %d: %+v, want %+v", i, g, want[i])
		}
	}

	// Asking again soon after asks nobody; after two minutes, the stop is
	// asked about again but not looked up again.
	p.Departures("Warschauer Str", time.Hour)
	time.Sleep(20 * time.Millisecond)
	mu.Lock()
	if fmt.Sprint(asked) != "[geocode Warschauer Str stoptimes de-VBB_de:11000:900120004 3600]" {
		t.Errorf("asked: %q", asked)
	}
	now = now.Add(2 * time.Minute)
	mu.Unlock()
	p.Departures("Warschauer Str", time.Hour)
	time.Sleep(20 * time.Millisecond)
	mu.Lock()
	if len(asked) != 3 || asked[2] != "stoptimes de-VBB_de:11000:900120004 3600" {
		t.Errorf("asked: %q", asked)
	}
	mu.Unlock()

	// An id is used as it is, and a stop that cannot be found gives nothing.
	if got := wait("de-VBB_de:11000:900120004", 3); len(got) != 3 {
		t.Errorf("by id: %+v", got)
	}
	p.Departures("Nowhere", time.Hour)
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if asked[3] != "stoptimes de-VBB_de:11000:900120004 3600" || asked[4] != "geocode Nowhere" || len(asked) != 5 {
		t.Errorf("asked: %q", asked)
	}
}
