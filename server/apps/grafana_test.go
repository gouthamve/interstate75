package apps

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gouthamve/interstate75/server/canvas"
)

// stack is a stand-in for a Grafana stack.
type stack struct {
	me        string
	alerts    []Alert
	shifts    map[string][]Shift
	pages     []Page
	incidents []Incident
	slos      []SLO
}

func (s *stack) Alerts(string, string) []Alert       { return s.alerts }
func (s *stack) Me(string) string                    { return s.me }
func (s *stack) Pages(string, []string, bool) []Page { return s.pages }
func (s *stack) Incidents(string) []Incident         { return s.incidents }
func (s *stack) SLOs(string) []SLO                   { return s.slos }
func (s *stack) Shifts(_, schedule string) []Shift {
	if s.shifts == nil {
		return nil
	}
	if shifts, ok := s.shifts[schedule]; ok {
		return shifts
	}
	return []Shift{}
}

// at is a time on testNow's day, or days after it.
func at(days, hour int) time.Time {
	return time.Date(testNow.Year(), testNow.Month(), testNow.Day()+days, hour, 0, 0, 0, time.UTC)
}

const me = "me@example.com"

func newStack() *stack {
	shift := func(schedule, who string, from, to time.Time) Shift {
		return Shift{Schedule: schedule, Who: who, Start: from, End: to}
	}
	return &stack{
		me: me,
		alerts: []Alert{
			{Name: "CheckoutPodsUnhealthy", Namespace: "checkout-1", Severity: "critical", Since: testNow.Add(-time.Hour)},
			{Name: "CheckoutPodsUnhealthy", Namespace: "checkout-2", Severity: "critical", Since: testNow.Add(-time.Hour)},
			{Name: "CheckoutLatencyHigh", Namespace: "checkout-1", Severity: "warning", Since: testNow.Add(-time.Hour)},
			{Name: "CheckoutLatencyHigh", Namespace: "checkout-1", Cluster: "b", Severity: "warning", Since: testNow.Add(-time.Hour)},
			{Name: "KubePodNotReady", Namespace: "checkout-2", Severity: "info", Since: testNow.Add(-time.Hour)},
			{Name: "SearchErrors", Namespace: "search-1", Severity: "critical", Since: testNow.Add(-time.Hour)},
			{Name: "Elsewhere", Namespace: "not-checkout-1", Severity: "critical", Since: testNow.Add(-time.Hour)},
		},
		shifts: map[string][]Shift{
			"Primary": {
				shift("Primary", "alice@example.com", at(0, 2), at(0, 10)),
				shift("Primary", me, at(0, 10), at(0, 15)),
				shift("Primary", "ME@example.com", at(0, 15), at(0, 18)), // straight on from the last
				shift("Primary", "alice@example.com", at(0, 18), at(1, 2)),
				shift("Primary", me, at(2, 10), at(2, 18)),
				shift("Primary", me, at(2, 18), at(2, 22)),
			},
			"Secondary": {
				shift("Secondary", "bob@example.com", at(0, 0), at(1, 0)),
			},
		},
		pages: []Page{
			{Title: "CheckoutPodsUnhealthy", Team: "Team Checkout", State: "firing", Alerts: 3, Since: testNow.Add(-5 * time.Minute)},
			{Title: "CheckoutQueueBacklog", Team: "Team Checkout", State: "acknowledged", Alerts: 1, Since: testNow.Add(-2 * time.Hour)},
		},
		incidents: []Incident{
			{Title: "Checkout errors in one region", Severity: "Major", Labels: []string{"team:checkout"}, Since: testNow.Add(-30 * time.Minute)},
			{Title: "Search: disk migration", Severity: "Maintenance", Labels: []string{"team:search"}, Since: testNow.Add(-7 * time.Hour)},
			{Title: "Game day", Severity: "Critical", Labels: []string{"team:checkout"}, Drill: true, Since: testNow.Add(-time.Hour)},
		},
		slos: []SLO{
			{Name: "Checkout: Writes Request Errors", Status: "OK", Budget: 0.97},
			{Name: "Checkout: Reads Latency", Status: "BREACHING", Budget: -0.08},
			{Name: "Checkout: Rules Evaluation", Status: "OK", Budget: 0.31},
			{Name: "Search: Writes", Status: "OK", Budget: 0.5},
			{Name: "Checkout: Alertmanager", Status: "NODATA", NoData: true},
			{Name: "Checkout: Distributor", Status: "BREACHING", Budget: 0.2}, // breaching, though budget is left
		},
	}
}

func grafanaEnv(s *stack, now *time.Time) Env {
	return Env{W: 64, H: 64, Grafana: s, Now: func() time.Time { return *now }}
}

func TestAlerts(t *testing.T) {
	s, now := newStack(), testNow
	app := build(t, "alerts", grafanaEnv(s, &now)).(*alerts)
	sum := app.current()
	var got []string
	for _, g := range sum.groups {
		got = append(got, g.name+"/"+strings.Join(g.namespaces, "+"))
	}
	if want := "CheckoutPodsUnhealthy/checkout-1+checkout-2, CheckoutLatencyHigh/checkout-1, KubePodNotReady/checkout-2"; strings.Join(got, ", ") != want {
		t.Errorf("groups: %s", strings.Join(got, ", "))
	}
	if sum.total != 5 || sum.ranks != [3]int{2, 2, 1} {
		t.Errorf("total %d, by severity %v", sum.total, sum.ranks)
	}
	// What was firing before the screen started is not news.
	if StatusOf(app) != Normal {
		t.Error("urgent about alerts that were already firing")
	}
	f := canvas.New(64, 64)
	app.Step(0.05, f)
	snapshot(t, "alerts", f)
	if f.Pix[(canvas.SmallH+3)*64] != red {
		t.Error("the first alert is not marked critical")
	}

	// A new critical alert makes it urgent for a while.
	s.alerts = append(slices.Clone(s.alerts), Alert{Name: "CheckoutQueueBacklog", Namespace: "checkout-3", Severity: "critical"})
	if StatusOf(app) != Urgent {
		t.Error("not urgent about a new critical alert")
	}
	now = now.Add(newAlertFor)
	if StatusOf(app) != Normal {
		t.Error("still urgent about an alert that is no longer new")
	}

	only, err := Parse("alerts", []byte("namespaces: [checkout-1]\nseverities: [Warning]"))
	if err != nil {
		t.Fatal(err)
	}
	if sum := only(grafanaEnv(s, &now)).(*alerts).current(); sum.total != 2 || len(sum.groups) != 1 {
		t.Errorf("severities: %d alerts in %d groups", sum.total, len(sum.groups))
	}

	// A filter on any label: here, leaving out a cluster.
	labelled := &stack{alerts: []Alert{
		{Name: "A", Namespace: "checkout-1", Severity: "critical", Labels: map[string]string{"alertname": "A", "namespace": "checkout-1", "cluster": "broken"}},
		{Name: "B", Namespace: "checkout-1", Severity: "critical", Labels: map[string]string{"alertname": "B", "namespace": "checkout-1", "cluster": "eu-1"}},
		{Name: "C", Namespace: "search-1", Severity: "critical", Labels: map[string]string{"alertname": "C", "namespace": "search-1", "cluster": "eu-1"}},
	}}
	for config, want := range map[string]string{
		"namespaces: [checkout-.*]\nfilter: '{cluster!=\"broken\"}'": "B",
		"filter: '{cluster=~\"eu-.*\"}'":                             "B C",
		"filter: 'namespace=\"search-1\", alertname!~\"A|B\"'":       "C",
	} {
		newApp, err := Parse("alerts", []byte(config))
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, g := range newApp(grafanaEnv(labelled, &now)).(*alerts).current().groups {
			names = append(names, g.name)
		}
		slices.Sort(names)
		if got := strings.Join(names, " "); got != want {
			t.Errorf("%s: %s, want %s", config, got, want)
		}
	}

	quiet := build(t, "alerts", grafanaEnv(&stack{alerts: []Alert{}}, &now))
	if StatusOf(quiet) != Hidden {
		t.Error("shown with nothing firing")
	}
	unknown := build(t, "alerts", grafanaEnv(&stack{}, &now))
	unknown.Step(0.05, f)
	if StatusOf(unknown) != Hidden || lit(f) == 0 {
		t.Error("before Grafana answers: hidden, and saying so when pinned")
	}
	for _, bad := range []string{"", "namespaces: [\"(\"]", "filter: '{cluster=\"a\"'", "filter: 'cluster=a'", "filter: '{cluster=~\"(\"}'"} {
		if _, err := Parse("alerts", []byte(bad)); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

func TestOncall(t *testing.T) {
	s, now := newStack(), testNow
	app := build(t, "oncall", grafanaEnv(s, &now)).(*oncall)

	cur, next, onNow, later, known := app.state()
	if !known || !onNow || cur.schedule != "Primary" || !cur.end.Equal(at(0, 18)) {
		t.Errorf("now: %+v on %v known %v", cur, onNow, known)
	}
	if !later || !next.start.Equal(at(2, 10)) || !next.end.Equal(at(2, 22)) {
		t.Errorf("next: %+v", next)
	}
	if StatusOf(app) != Normal {
		t.Error("urgent while on call")
	}
	f := canvas.New(64, 64)
	app.Step(0.05, f)
	snapshot(t, "oncall-now", f)

	now = at(1, 12)
	if _, _, onNow, _, _ := app.state(); onNow || StatusOf(app) != Normal {
		t.Error("on call the day after")
	}
	app.Step(0.05, f)
	snapshot(t, "oncall-next", f)

	now = at(2, 10).Add(-10 * time.Minute)
	if StatusOf(app) != Urgent {
		t.Error("not urgent just before a shift")
	}
	overlay := build(t, "oncall", Env{W: 64, H: 64, Grafana: s, Overlay: true, Now: func() time.Time { return now }})
	f.Fill(0x00FF00)
	overlay.Step(0.05, f)
	if f.Pix[0] != 0x00FF00 || f.Pix[63*64] == 0x00FF00 {
		t.Error("the heads-up is not a banner")
	}

	someone, err := Parse("oncall", []byte("schedules: [Primary]\nuser: carol@example.com"))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, onNow, later, known := someone(grafanaEnv(s, &now)).(*oncall).state(); onNow || later || !known {
		t.Error("carol is never on call")
	}

	s.me = ""
	if StatusOf(app) != Hidden {
		t.Error("shown before knowing who is logged in")
	}
	if _, err := Parse("oncall", nil); err == nil {
		t.Error("an oncall screen without schedules")
	}
}

func TestOncallNow(t *testing.T) {
	s, now := newStack(), testNow
	app := build(t, "oncall-now", grafanaEnv(s, &now)).(*oncallNow)
	rows, known := app.rows()
	if !known || len(rows) != 2 {
		t.Fatalf("%d rows, known %v", len(rows), known)
	}
	if rows[0].detail != "18:00 me" || rows[0].mark != red {
		t.Errorf("primary: %q, marked %06x", rows[0].detail, rows[0].mark)
	}
	if rows[1].detail != "00:00 bob" || rows[1].mark == red {
		t.Errorf("secondary: %q, marked %06x", rows[1].detail, rows[1].mark)
	}
	f := canvas.New(64, 64)
	app.Step(0.05, f)
	snapshot(t, "oncall-who", f)

	now = at(1, 4)
	if rows, _ := app.rows(); rows[0].detail != "nobody" || rows[0].mark != dimGrey {
		t.Errorf("gap in the schedule: %q", rows[0].detail)
	}
}

func TestPages(t *testing.T) {
	s, now := newStack(), testNow
	app := build(t, "pages", grafanaEnv(s, &now))
	if StatusOf(app) != Urgent {
		t.Error("not urgent while paging")
	}
	f := canvas.New(64, 64)
	app.Step(0.05, f)
	snapshot(t, "pages", f)

	for settings, want := range map[string]Status{
		"mine: true\nwhen_on_call: [Primary]":   Urgent, // I am on call
		"mine: true\nwhen_on_call: [Secondary]": Normal, // bob is
	} {
		make, err := Parse("pages", []byte(settings))
		if err != nil {
			t.Fatal(err)
		}
		if got := StatusOf(make(grafanaEnv(s, &now))); got != want {
			t.Errorf("%q: status %v, want %v", settings, got, want)
		}
	}

	s.pages = s.pages[1:] // acknowledged
	if StatusOf(app) != Normal {
		t.Error("urgent about an acknowledged page")
	}
	s.pages = []Page{}
	if StatusOf(app) != Hidden {
		t.Error("shown with nothing paging")
	}
	if _, err := Parse("pages", nil); err == nil {
		t.Error("a pages screen for nobody")
	}
}

func TestIncidents(t *testing.T) {
	s, now := newStack(), testNow
	titles := func(settings string) string {
		make, err := Parse("incidents", []byte(settings))
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, in := range make(grafanaEnv(s, &now)).(*incidents).open() {
			got = append(got, in.Title)
		}
		return strings.Join(got, ", ")
	}
	if got := titles(""); got != "Checkout errors in one region, Search: disk migration" {
		t.Errorf("all: %s", got)
	}
	if got := titles("labels: [team:checkout]\ndrills: true"); got != "Checkout errors in one region, Game day" {
		t.Errorf("checkout's, with drills: %s", got)
	}
	if got := titles("severities: [critical, major]"); got != "Checkout errors in one region" {
		t.Errorf("serious: %s", got)
	}
	app, f := build(t, "incidents", grafanaEnv(s, &now)), canvas.New(64, 64)
	app.Step(0.05, f)
	snapshot(t, "incidents", f)
	if StatusOf(app) != Normal {
		t.Error("not shown with incidents open")
	}
	s.incidents = []Incident{}
	if StatusOf(app) != Hidden {
		t.Error("shown with no incidents")
	}
}

func TestSLO(t *testing.T) {
	s, now := newStack(), testNow
	app := build(t, "slo", grafanaEnv(s, &now)).(*slo)
	var got []string
	for _, x := range app.shown() {
		got = append(got, x.Name)
	}
	if want := "Checkout: Reads Latency, Checkout: Distributor, Checkout: Rules Evaluation, Checkout: Writes Request Errors, Checkout: Alertmanager"; strings.Join(got, ", ") != want {
		t.Errorf("shown: %s", strings.Join(got, ", "))
	}
	f := canvas.New(64, 64)
	app.Step(0.05, f)
	snapshot(t, "slo", f)
	if f.Pix[(canvas.SmallH+3)*64] != red {
		t.Error("the breaching SLO is not first, in red")
	}
	if _, err := Parse("slo", nil); err == nil {
		t.Error("an slo screen without slos")
	}
}

func TestWhenAndLength(t *testing.T) {
	for _, c := range []struct {
		t    time.Time
		want string
	}{
		{at(0, 18), "18:00"}, {at(1, 3), "Wed 03:00"}, {at(5, 3), "Sun 03:00"}, {at(6, 3), "Mon 30 Nov"},
	} {
		if got := when(c.t, testNow); got != c.want {
			t.Errorf("when(%v) = %q, want %q", c.t, got, c.want)
		}
	}
	for d, want := range map[time.Duration]string{
		10 * time.Minute: "10m", 3*time.Hour + 10*time.Minute: "3h10m", 5 * time.Hour: "5h",
		50 * time.Hour: "2d2h", 48 * time.Hour: "2d",
	} {
		if got := length(d); got != want {
			t.Errorf("length(%v) = %q, want %q", d, got, want)
		}
	}
}
