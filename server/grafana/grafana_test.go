package grafana

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gouthamve/interstate75/server/apps"
)

// fakeGcx answers gcx commands with canned output, by the words they
// start with, and remembers what it was asked.
type fakeGcx struct {
	mu      sync.Mutex
	answers map[string]string
	fail    bool
	ran     [][]string
}

func (g *fakeGcx) run(_ context.Context, args []string) ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.ran = append(g.ran, args)
	if g.fail {
		return nil, errors.New("gcx: not logged in")
	}
	cmd, best := command(args), ""
	for k := range g.answers { // the longest that the command starts with, as ids follow some
		if (cmd == k || strings.HasPrefix(cmd, k+" ")) && len(k) > len(best) {
			best = k
		}
	}
	if best == "" {
		return nil, errors.New("unexpected command " + cmd)
	}
	return []byte(g.answers[best]), nil
}

func (g *fakeGcx) runs() [][]string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.ran)
}

var testNow = time.Date(2026, 12, 8, 14, 0, 0, 0, time.UTC)

func newFake(defaultContext string) (*Client, *fakeGcx, *time.Time) {
	now := testNow
	g := &fakeGcx{answers: map[string]string{
		"alert instances list": `[
			{"labels": {"alertname": "CheckoutPodsUnhealthy", "namespace": "checkout-1", "cluster": "eu-1", "severity": "Critical", "pod": "p-1"}, "since": "2026-12-08T13:00:00Z"},
			{"labels": {"alertname": "Watchdog"}, "since": null}
		]`,
		"irm oncall users current": `{"pk": "U1", "email": "me@example.com", "username": "me@example.com"}`,
		"irm oncall schedules list": `[
			{"metadata": {"name": "S1"}, "spec": {"name": "Checkout Primary"}},
			{"metadata": {"name": "S2"}, "spec": {"name": "Checkout Secondary"}}
		]`,
		"irm oncall schedules list-final-shifts": `[
			{"user_email": "bob@example.com", "shift_start": "2026-12-08T15:00:00Z", "shift_end": "2026-12-09T03:00:00Z"},
			{"user_email": "me@example.com", "shift_start": "2026-12-08T03:00:00Z", "shift_end": "2026-12-08T15:00:00Z"}
		]`,
		"irm oncall teams list": `[{"metadata": {"name": "T1"}, "spec": {"name": "Team Checkout"}}]`,
		"irm oncall alert-groups list": `{"items": [
			{"spec": {"team": {"name": "Team Checkout"}}, "status": {"title": "Old", "state": "acknowledged", "severity": "critical", "alertsCount": 1, "timestamps": {"started": "2026-12-08T10:00:00Z"}}},
			{"spec": {"team": {"name": "Team Checkout"}}, "status": {"title": "New", "state": "firing", "severity": "critical", "alertsCount": 4, "timestamps": {"started": "2026-12-08T13:55:00Z"}}}
		]}`,
		"irm incidents list": `[{"spec": {"title": "Writes failing", "severity": "Major", "isDrill": false, "incidentStart": "2026-12-08T12:40:33.701Z", "labels": [{"label": "team:checkout"}, {"label": "team:checkout"}]}}]`,
		"slo definitions status": `[{"uuid": "a", "name": "Checkout: Writes", "status": "BREACHING", "budget": -0.08, "sli": 0.9945, "objective": 0.995, "burnRate": 0},
			{"uuid": "b", "name": "Checkout: Reads", "status": "NODATA", "budget": null, "sli": null, "objective": 0.995}]`,
	}}
	c := newClient(defaultContext, func() time.Time { return now })
	c.run = g.run
	return c, g, &now
}

// eventually asks until the answer is known, or fails.
func eventually[T any](t *testing.T, ask func() T, known func(T) bool) T {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		v := ask()
		if known(v) {
			return v
		}
		if time.Now().After(deadline) {
			t.Fatal("no answer")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func notNil[T any](v []T) bool { return v != nil }

func TestAlerts(t *testing.T) {
	c, g, now := newFake("work")
	if got := c.Alerts("", ""); got != nil {
		t.Fatalf("answered before gcx ran: %v", got)
	}
	got := eventually(t, func() []apps.Alert { return c.Alerts("", "") }, notNil)
	want := []apps.Alert{
		{Name: "CheckoutPodsUnhealthy", Namespace: "checkout-1", Cluster: "eu-1", Severity: "critical", Since: time.Date(2026, 12, 8, 13, 0, 0, 0, time.UTC),
			Labels: map[string]string{"alertname": "CheckoutPodsUnhealthy", "namespace": "checkout-1", "cluster": "eu-1", "severity": "Critical", "pod": "p-1"}},
		{Name: "Watchdog", Labels: map[string]string{"alertname": "Watchdog"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("alerts %+v", got)
	}
	runs := g.runs()
	if len(runs) != 1 {
		t.Fatalf("gcx ran %d times for one answer", len(runs))
	}
	if args := strings.Join(runs[0], " "); !strings.HasPrefix(args, "--no-color --context work alert instances list --state firing --jq ") || !strings.HasSuffix(args, " -o json") {
		t.Errorf("ran gcx %s", args)
	}

	// Another screen's context, and a datasource, are asked about apart.
	eventually(t, func() []apps.Alert { return c.Alerts("dev", "ruler") }, notNil)
	if args := strings.Join(g.runs()[1], " "); !strings.Contains(args, "--context dev ") || !strings.Contains(args, "--datasource ruler") {
		t.Errorf("ran gcx %s", args)
	}

	// Asked again soon: from the cache. Later, gcx runs again; when that
	// fails, the last answer stays.
	c.Alerts("", "")
	if n := len(g.runs()); n != 2 {
		t.Errorf("gcx ran %d times, want 2", n)
	}
	g.mu.Lock()
	g.fail = true
	g.mu.Unlock()
	*now = now.Add(alertsEvery)
	c.Alerts("", "")
	eventually(t, func() int { return len(g.runs()) }, func(n int) bool { return n == 3 })
	time.Sleep(20 * time.Millisecond)
	if got := c.Alerts("", ""); len(got) != 2 {
		t.Errorf("after a failure: %v", got)
	}
}

func TestShifts(t *testing.T) {
	c, g, _ := newFake("")
	got := eventually(t, func() []apps.Shift { return c.Shifts("", "checkout primary") }, notNil)
	if len(got) != 2 || got[0].Who != "me@example.com" || got[0].Schedule != "checkout primary" || !got[1].Start.Equal(time.Date(2026, 12, 8, 15, 0, 0, 0, time.UTC)) {
		t.Errorf("shifts %+v", got)
	}
	var shifts []string
	for _, args := range g.runs() {
		if strings.HasPrefix(command(args), "irm oncall schedules list-final-shifts") {
			shifts = args
		}
	}
	if want := "--no-color irm oncall schedules list-final-shifts S1 --start 2026-12-08 --end 2026-12-29 --timezone UTC -o json"; strings.Join(shifts, " ") != want {
		t.Errorf("ran gcx %s", strings.Join(shifts, " "))
	}

	// The schedules are listed once for all the names looked up.
	eventually(t, func() []apps.Shift { return c.Shifts("", "Checkout Secondary") }, notNil)
	if none := eventually(t, func() []apps.Shift { return c.Shifts("", "No Such Schedule") }, notNil); len(none) != 0 {
		t.Errorf("an unknown schedule has shifts: %v", none)
	}
	lists := 0
	for _, args := range g.runs() {
		if command(args) == "irm oncall schedules list" {
			lists++
		}
	}
	if lists != 1 {
		t.Errorf("schedules listed %d times", lists)
	}

	if me := eventually(t, func() string { return c.Me("") }, func(s string) bool { return s != "" }); me != "me@example.com" {
		t.Errorf("me: %q", me)
	}
}

func TestPages(t *testing.T) {
	c, g, _ := newFake("")
	got := eventually(t, func() []apps.Page { return c.Pages("", []string{"Team Checkout"}, false) }, notNil)
	if len(got) != 2 || got[0].Title != "New" || got[0].State != "firing" || got[0].Alerts != 4 || got[0].Team != "Team Checkout" {
		t.Errorf("pages %+v", got)
	}
	runs := g.runs()
	if args := strings.Join(runs[len(runs)-1], " "); !strings.Contains(args, "--state firing,acknowledged") || !strings.Contains(args, "--team T1") {
		t.Errorf("ran gcx %s", args)
	}

	if none := eventually(t, func() []apps.Page { return c.Pages("", []string{"Nobody"}, false) }, notNil); len(none) != 0 {
		t.Errorf("an unknown team's pages are everyone's: %v", none)
	}
	eventually(t, func() []apps.Page { return c.Pages("", nil, true) }, notNil)
	runs = g.runs()
	if args := strings.Join(runs[len(runs)-1], " "); !strings.Contains(args, "--mine") || strings.Contains(args, "--team") {
		t.Errorf("ran gcx %s", args)
	}
}

func TestIncidentsAndSLOs(t *testing.T) {
	c, _, _ := newFake("")
	incidents := eventually(t, func() []apps.Incident { return c.Incidents("") }, notNil)
	if len(incidents) != 1 || incidents[0].Title != "Writes failing" || !slices.Equal(incidents[0].Labels, []string{"team:checkout"}) {
		t.Errorf("incidents %+v", incidents)
	}
	slos := eventually(t, func() []apps.SLO { return c.SLOs("") }, notNil)
	if len(slos) != 2 || slos[0].Budget != -0.08 || slos[0].Status != "BREACHING" || slos[0].NoData || !slos[1].NoData {
		t.Errorf("slos %+v", slos)
	}
}

func TestGcxError(t *testing.T) {
	stderr := `{"class":"warning","summary":"cannot read the timezone"}
{"type":"gcx.error","schema_version":"1","error":{"summary":"Resource not found","exitCode":1,"details":"{\"detail\":\"Not found.\"} (HTTP 404)"}}
`
	if got := gcxError([]byte(stderr)); got != `Resource not found: {"detail":"Not found."} (HTTP 404)` {
		t.Errorf("got %q", got)
	}
	if got := gcxError([]byte("panic: oh no\n\ngoroutine 1\n")); got != "goroutine 1" {
		t.Errorf("got %q", got)
	}
	if got := command([]string{"--no-color", "--context", "work", "irm", "oncall", "schedules", "list-final-shifts", "S1", "--start", "x"}); got != "irm oncall schedules list-final-shifts S1" {
		t.Errorf("command %q", got)
	}
}
