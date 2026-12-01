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

var noon = time.Date(2026, 11, 24, 12, 0, 0, 0, time.FixedZone("CET", 3600))

func stamp(in time.Duration) string { return noon.Add(in).Format(time.RFC3339) }

// leg is one leg of a journey as the API writes it.
func leg(line string, depart, arrive time.Duration) string {
	if line == "" {
		return fmt.Sprintf(`{"walking": true, "departure": %q, "arrival": %q, "origin": {"address": "Home"}}`, stamp(depart), stamp(arrive))
	}
	return fmt.Sprintf(`{"departure": null, "plannedDeparture": %q, "arrival": %q, "direction": "Hauptbahnhof",
		"origin": {"name": "U Rotes Rathaus"}, "line": {"name": %q, "product": "subway", "color": {"fg": "#fff", "bg": "#805233"}}}`,
		stamp(depart), stamp(arrive), line)
}

func TestJourneys(t *testing.T) {
	var mu sync.Mutex
	now := noon
	var asked []string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		q := r.URL.Query()
		switch r.URL.Path {
		case "/locations":
			asked = append(asked, "locate "+q.Get("query"))
			switch q.Get("query") {
			case "Home Street 1":
				fmt.Fprint(w, `[{"type": "location", "id": "1", "latitude": 52.5, "longitude": 13.4, "address": "Home Street 1, 10178 Berlin"}]`)
			case "Alexanderplatz":
				fmt.Fprint(w, `[{"type": "stop", "id": "900100003", "name": "S+U Alexanderplatz", "location": {"latitude": 52.52, "longitude": 13.41}}]`)
			default:
				fmt.Fprint(w, `[]`)
			}
		case "/journeys":
			if q.Get("from.address") != "Home Street 1, 10178 Berlin" || q.Get("from.latitude") != "52.500000" || q.Get("to") != "900100003" {
				t.Errorf("journey asked for with %v", q)
			}
			if q.Get("arrival") != "" {
				asked = append(asked, "arrive by "+q.Get("arrival"))
				// The one in the middle is cancelled, and they come out of order.
				fmt.Fprintf(w, `{"journeys": [
					{"legs": [%s, %s, %s]},
					{"legs": [%s, {"cancelled": true, "plannedDeparture": %q, "plannedArrival": %q, "line": {"name": "U5"}}]},
					{"legs": [%s, %s]}]}`,
					leg("", 20*time.Minute, 23*time.Minute), leg("U 5", 23*time.Minute, 30*time.Minute), leg("", 30*time.Minute, 34*time.Minute),
					leg("", 15*time.Minute, 18*time.Minute), stamp(18*time.Minute), stamp(25*time.Minute),
					leg("", 10*time.Minute, 13*time.Minute), leg("U5", 13*time.Minute, 20*time.Minute))
				return
			}
			asked = append(asked, "leave at "+q.Get("departure"))
			fmt.Fprintf(w, `{"journeys": [{"legs": [%s]}]}`, leg("M4", 50*time.Minute, 58*time.Minute))
		default:
			http.NotFound(w, r)
		}
	}))
	defer api.Close()
	p := newPlanner(api.URL, "", func() time.Time { mu.Lock(); defer mu.Unlock(); return now })
	by := noon.Add(40 * time.Minute)

	// Nothing is known at first; it arrives without being waited for.
	wait := func(to string, want int) []apps.Journey {
		t.Helper()
		for range 200 {
			if got := p.Journeys("Home Street 1", to, by); len(got) == want {
				return got
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatalf("never got %d journeys to %s", want, to)
		return nil
	}
	if got := p.Journeys("Home Street 1", "Alexanderplatz", by); got != nil {
		t.Fatalf("journeys known before asking: %v", got)
	}
	got := wait("Alexanderplatz", 2)
	first, last := got[0], got[1]
	if !first.Leave.Equal(noon.Add(10*time.Minute)) || !last.Leave.Equal(noon.Add(20*time.Minute)) || !last.Arrive.Equal(noon.Add(34*time.Minute)) {
		t.Errorf("journeys: %+v", got)
	}
	if len(last.Rides) != 1 || last.Rides[0] != (apps.Ride{Line: "U5", Direction: "Hauptbahnhof", From: "U Rotes Rathaus", Depart: last.Rides[0].Depart, Colour: 0x805233, Text: 0xFFFFFF}) || !last.Rides[0].Depart.Equal(noon.Add(23*time.Minute)) {
		t.Errorf("rides: %+v", last.Rides)
	}

	// Asking again within the minute asks nobody; places are remembered.
	p.Journeys("Home Street 1", "Alexanderplatz", by)
	time.Sleep(20 * time.Millisecond)
	mu.Lock()
	if len(asked) != 3 {
		t.Errorf("asked: %q", asked)
	}
	// Once they have all left, the next ones are asked for instead.
	now = noon.Add(25 * time.Minute)
	mu.Unlock()
	if got := wait("Alexanderplatz", 1); got[0].Rides[0].Line != "M4" {
		t.Errorf("after the last one left: %+v", got)
	}
	mu.Lock()
	if len(asked) != 5 || asked[4] != "leave at "+stamp(25*time.Minute) {
		t.Errorf("asked: %q", asked)
	}
	mu.Unlock()

	// A place that cannot be found gives nothing, and is not asked about
	// over and over.
	p.Journeys("Home Street 1", "Nowhere", by)
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	now = now.Add(2 * time.Minute)
	mu.Unlock()
	p.Journeys("Home Street 1", "Nowhere", by)
	time.Sleep(50 * time.Millisecond)
	found := p.Journeys("Home Street 1", "Nowhere", by)
	mu.Lock()
	defer mu.Unlock()
	lookups := 0
	for _, a := range asked {
		if a == "locate Nowhere" {
			lookups++
		}
	}
	if lookups != 1 || found != nil {
		t.Errorf("a place that does not exist: looked up %d times", lookups)
	}
}

func TestColour(t *testing.T) {
	for in, want := range map[string]uint32{"#fff": 0xFFFFFF, "#805233": 0x805233, "": 7, "#12": 7, "nonsense": 7} {
		if got := colour(in, 7); got != want {
			t.Errorf("colour(%q) = %06x, want %06x", in, got, want)
		}
	}
}
