package apps

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gouthamve/interstate75/server/canvas"
)

// What the Grafana screens draw things in, by how bad they are.
const (
	red    uint32 = 0xFF453A
	amber  uint32 = 0xFF9F0A
	yellow uint32 = 0xFFD60A
	green  uint32 = 0x30D158
	blue   uint32 = 0x64D2FF
)

// asking is shown while Grafana has not answered yet.
const asking = "ASKING GRAFANA"

// grafanaSettings are what every Grafana screen has.
type grafanaSettings struct {
	// Context is the gcx context to ask, when not the one in the grafana
	// block of the config file (or gcx's current one).
	Context string `yaml:"context"`
	// Color is for headings; the panel's picked colour if left out.
	Color Colour `yaml:"color"`
}

// patterns compiles regular expressions from a setting, each matching the
// whole of a name, or anywhere in it when anywhere is set.
func patterns(setting string, exprs []string, anywhere bool) ([]*regexp.Regexp, error) {
	out := make([]*regexp.Regexp, 0, len(exprs))
	for _, e := range exprs {
		expr := e
		if !anywhere {
			expr = "^(?:" + e + ")$"
		}
		re, err := regexp.Compile(expr)
		if err != nil {
			return nil, fmt.Errorf("%s: %q is not a regular expression: %v", setting, e, err)
		}
		out = append(out, re)
	}
	return out, nil
}

func matchesAny(res []*regexp.Regexp, s string) bool {
	for _, re := range res {
		if re.MatchString(s) {
			return true
		}
	}
	return false
}

// oneOf reports whether s is in the set, ignoring case; an empty set
// has everything in it.
func oneOf(set []string, s string) bool {
	if len(set) == 0 {
		return true
	}
	for _, v := range set {
		if strings.EqualFold(v, s) {
			return true
		}
	}
	return false
}

type alertsSettings struct {
	grafanaSettings `yaml:",inline"`
	// Namespaces picks the alerts by their namespace label: regular
	// expressions matching the whole of it, like checkout-.*.
	Namespaces []string `yaml:"namespaces"`
	// Severities leaves out alerts with other severity labels, if given.
	Severities []string `yaml:"severities"`
	// Filter picks alerts by any of their labels, in Prometheus' way of
	// writing it, like {cluster!="eu-1", team=~"checkout|payments"}.
	Filter string `yaml:"filter"`
	// Datasource is the uid of a Mimir or Loki datasource whose ruler's
	// alerts to show, instead of Grafana-managed ones.
	Datasource string `yaml:"datasource"`
}

func (s alertsSettings) Check() error {
	if len(s.Namespaces) == 0 && s.Filter == "" {
		return errors.New("namespaces is missing: give the namespaces to show alerts for, like [checkout-.*], or a filter")
	}
	if _, err := parseSelector(s.Filter); err != nil {
		return fmt.Errorf("filter: %v", err)
	}
	_, err := patterns("namespaces", s.Namespaces, false)
	return err
}

// newAlertFor is how long a critical alert counts as new, and makes the
// screen urgent.
const newAlertFor = 5 * time.Minute

// alerts shows what is firing in some namespaces, grouped by alert: the
// worst first, then the commonest.
type alerts struct {
	env        Env
	s          alertsSettings
	namespaces []*regexp.Regexp
	filter     selector
	elapsed    float64
	summary    derived[Alert, *alertSummary]
	seen       map[string]time.Time // when each critical alert was first seen; zero for those firing from the start
	primed     bool                 // seen has been filled from a first answer
}

type alertGroup struct {
	name       string
	rank       int // of the worst severity: 0 is critical
	count      int
	namespaces []string
}

type alertSummary struct {
	groups  []alertGroup
	total   int
	ranks   [3]int    // alerts of each rank
	newest  time.Time // when the latest critical alert was first seen
	unknown bool      // there has been no answer yet
}

func newAlerts(env Env, s alertsSettings) App {
	ns, _ := patterns("namespaces", s.Namespaces, false) // checked already
	filter, _ := parseSelector(s.Filter)
	return &alerts{env: env, s: s, namespaces: ns, filter: filter, seen: map[string]time.Time{}}
}

// severityRank puts severities in order, worst first.
func severityRank(severity string) int {
	switch strings.ToLower(severity) {
	case "critical", "page", "high":
		return 0
	case "warning", "error", "major", "medium":
		return 1
	}
	return 2
}

var rankColours = [3]uint32{red, amber, blue}

func (a *alerts) current() *alertSummary {
	return a.summary.of(a.env.grafana().Alerts(a.s.Context, a.s.Datasource), a.summarise)
}

func (a *alerts) summarise(all []Alert) *alertSummary {
	if all == nil {
		return &alertSummary{unknown: true}
	}
	now := a.env.now()
	sum := &alertSummary{}
	byName := map[string]*alertGroup{}
	seen := map[string]time.Time{}
	for _, al := range all {
		if len(a.namespaces) > 0 && !matchesAny(a.namespaces, al.Namespace) || !oneOf(a.s.Severities, al.Severity) || !a.filter.matches(al.Labels) {
			continue
		}
		rank := severityRank(al.Severity)
		sum.total++
		sum.ranks[rank]++
		g := byName[al.Name]
		if g == nil {
			g = &alertGroup{name: al.Name, rank: rank}
			byName[al.Name] = g
		}
		g.count++
		g.rank = min(g.rank, rank)
		if !slices.Contains(g.namespaces, al.Namespace) {
			g.namespaces = append(g.namespaces, al.Namespace)
		}
		if rank == 0 {
			k := al.Name + "\x00" + al.Namespace + "\x00" + al.Cluster
			first, ok := a.seen[k]
			if !ok && a.primed {
				first = now
			}
			seen[k] = first
			if first.After(sum.newest) {
				sum.newest = first
			}
		}
	}
	a.seen, a.primed = seen, true
	for _, g := range byName {
		sum.groups = append(sum.groups, *g)
	}
	slices.SortFunc(sum.groups, func(x, y alertGroup) int {
		if x.rank != y.rank {
			return x.rank - y.rank
		}
		if x.count != y.count {
			return y.count - x.count
		}
		return strings.Compare(x.name, y.name)
	})
	return sum
}

func (a *alerts) Status() Status {
	sum := a.current()
	switch {
	case sum.total == 0:
		return Hidden
	case !sum.newest.IsZero() && a.env.now().Sub(sum.newest) < newAlertFor:
		return Urgent
	}
	return Normal
}

func (a *alerts) Step(dt float64, f *canvas.Frame) {
	a.elapsed += dt
	sum := a.current()
	if a.env.Overlay {
		if len(sum.groups) > 0 {
			names := make([]string, 0, 5)
			for _, g := range sum.groups[:min(5, len(sum.groups))] {
				names = append(names, g.name)
			}
			Banner(f, "ALERTS: "+strings.Join(names, " / "), rankColours[sum.groups[0].rank], a.env.now())
		}
		return
	}
	f.Fill(0)
	switch {
	case sum.unknown:
		paragraph(f, 0, f.H, asking, grey)
		return
	case sum.total == 0:
		paragraph(f, 0, f.H, "NO ALERTS", green)
		return
	}
	top := heading(f, "ALERTS", strconv.Itoa(sum.total), a.env.colour(a.s.Color), rankColours[sum.groups[0].rank])
	if top > 0 { // the heading's rule, split by severity
		x := 0
		for rank, n := range sum.ranks {
			w := (n*f.W + sum.total - 1) / sum.total
			f.Rect(x, canvas.SmallH+1, min(w, f.W-x), 1, rankColours[rank])
			x += w
		}
	}
	rows := make([]row, len(sum.groups))
	for i, g := range sum.groups {
		where := g.namespaces[0]
		if len(g.namespaces) > 1 {
			where = fmt.Sprintf("%d ns", len(g.namespaces))
		}
		if g.count > 1 {
			where = fmt.Sprintf("%dx %s", g.count, where)
		}
		rows[i] = row{mark: rankColours[g.rank], text: g.name, detail: where}
	}
	list(f, top, rows, a.elapsed)
}
