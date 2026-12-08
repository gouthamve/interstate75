package grafana

import (
	"context"
	"fmt"
	"log"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/gouthamve/interstate75/server/apps"
)

// How often each answer is looked up again while it is being asked for.
const (
	alertsEvery    = time.Minute
	shiftsEvery    = 10 * time.Minute
	pagesEvery     = 30 * time.Second
	incidentsEvery = 2 * time.Minute
	slosEvery      = 5 * time.Minute
	meEvery        = time.Hour
	namesLife      = time.Hour // schedule and team ids, by name
	shiftsAhead    = 21        // days of shifts looked up
)

func key(parts ...string) string { return strings.Join(parts, "\x00") }

// alertFields is what is kept of each alert instance. Picking it out in
// gcx keeps the output small: there can be thousands firing.
const alertFields = `[.[] | {name: .labels.alertname, namespace: .labels.namespace, cluster: .labels.cluster, severity: .labels.severity, since: .activeAt}]`

func (c *Client) Alerts(setting, datasource string) []apps.Alert {
	gctx := c.contextFor(setting)
	v, _ := cached(c, key("alerts", gctx, datasource), alertsEvery, func(ctx context.Context) ([]apps.Alert, error) {
		args := []string{"alert", "instances", "list", "--state", "firing", "--jq", alertFields}
		if datasource != "" {
			args = append(args, "--datasource", datasource)
		}
		var found []struct {
			Name      string    `json:"name"`
			Namespace string    `json:"namespace"`
			Cluster   string    `json:"cluster"`
			Severity  string    `json:"severity"`
			Since     time.Time `json:"since"`
		}
		if err := c.gcxJSON(ctx, gctx, &found, args...); err != nil {
			return nil, err
		}
		out := make([]apps.Alert, 0, len(found))
		for _, a := range found {
			out = append(out, apps.Alert{Name: a.Name, Namespace: a.Namespace, Cluster: a.Cluster, Severity: strings.ToLower(a.Severity), Since: a.Since})
		}
		return out, nil
	})
	return v
}

func (c *Client) Me(setting string) string {
	gctx := c.contextFor(setting)
	v, _ := cached(c, key("me", gctx), meEvery, func(ctx context.Context) (string, error) {
		var me struct {
			Email    string `json:"email"`
			Username string `json:"username"`
		}
		if err := c.gcxJSON(ctx, gctx, &me, "irm", "oncall", "users", "current"); err != nil {
			return "", err
		}
		if me.Email == "" {
			return me.Username, nil
		}
		return me.Email, nil
	})
	return v
}

func (c *Client) Shifts(setting, schedule string) []apps.Shift {
	gctx := c.contextFor(setting)
	v, _ := cached(c, key("shifts", gctx, schedule), shiftsEvery, func(ctx context.Context) ([]apps.Shift, error) {
		return c.shifts(ctx, gctx, schedule)
	})
	return v
}

func (c *Client) shifts(ctx context.Context, gctx, name string) ([]apps.Shift, error) {
	id, err := c.id(ctx, gctx, "schedule", name, []string{"irm", "oncall", "schedules", "list"})
	if err != nil || id == "" {
		return []apps.Shift{}, err
	}
	today := c.now().UTC()
	var found []struct {
		Email    string    `json:"user_email"`
		Username string    `json:"user_username"`
		Start    time.Time `json:"shift_start"`
		End      time.Time `json:"shift_end"`
	}
	err = c.gcxJSON(ctx, gctx, &found, "irm", "oncall", "schedules", "list-final-shifts", id,
		"--start", today.Format(time.DateOnly), "--end", today.AddDate(0, 0, shiftsAhead).Format(time.DateOnly), "--timezone", "UTC")
	if err != nil {
		return nil, err
	}
	out := make([]apps.Shift, 0, len(found))
	for _, s := range found {
		who := s.Email
		if who == "" {
			who = s.Username
		}
		out = append(out, apps.Shift{Schedule: name, Who: who, Start: s.Start, End: s.End})
	}
	sort.SliceStable(out, func(i, k int) bool { return out[i].Start.Before(out[k].Start) })
	return out, nil
}

// named is how gcx lists OnCall schedules and teams.
type named struct {
	Metadata struct {
		Name string `json:"name"` // the id
	} `json:"metadata"`
	Spec struct {
		Name string `json:"name"`
	} `json:"spec"`
}

// id finds the id of the OnCall schedule or team with a name, ignoring
// case. A name that matches none is logged, and has the id "".
func (c *Client) id(ctx context.Context, gctx, kind, name string, list []string) (string, error) {
	all, err := remembered(ctx, c, key(kind+"s", gctx), namesLife, func(ctx context.Context) ([]named, error) {
		var all []named
		return all, c.gcxJSON(ctx, gctx, &all, list...)
	})
	if err != nil {
		return "", err
	}
	var near []string
	for _, n := range all {
		if strings.EqualFold(n.Spec.Name, name) {
			return n.Metadata.Name, nil
		}
		if len(near) < 5 && similar(n.Spec.Name, name) {
			near = append(near, fmt.Sprintf("%q", n.Spec.Name))
		}
	}
	hint := ""
	if len(near) > 0 {
		hint = "; did you mean " + strings.Join(near, ", ")
	}
	log.Printf("grafana: there is no OnCall %s called %q%s", kind, name, hint)
	return "", nil
}

// similar is whether two names share a word.
func similar(a, b string) bool {
	words := strings.Fields(strings.ToLower(b))
	for _, w := range strings.Fields(strings.ToLower(a)) {
		if len(w) > 2 && slices.Contains(words, w) {
			return true
		}
	}
	return false
}

func (c *Client) Pages(setting string, teams []string, mine bool) []apps.Page {
	gctx := c.contextFor(setting)
	k := key(append([]string{"pages", gctx, fmt.Sprint(mine)}, teams...)...)
	v, _ := cached(c, k, pagesEvery, func(ctx context.Context) ([]apps.Page, error) {
		args := []string{"irm", "oncall", "alert-groups", "list", "--state", "firing,acknowledged", "--limit", "50"}
		if mine {
			args = append(args, "--mine")
		}
		var ids []string
		for _, team := range teams {
			id, err := c.id(ctx, gctx, "team", team, []string{"irm", "oncall", "teams", "list"})
			if err != nil {
				return nil, err
			}
			if id != "" {
				ids = append(ids, id)
			}
		}
		if len(teams) > 0 && len(ids) == 0 {
			return []apps.Page{}, nil // none of the teams is known: do not list everyone's
		}
		if len(ids) > 0 {
			args = append(args, "--team", strings.Join(ids, ","))
		}
		var found struct {
			Items []struct {
				Spec struct {
					Team struct {
						Name string `json:"name"`
					} `json:"team"`
				} `json:"spec"`
				Status struct {
					Title       string `json:"title"`
					State       string `json:"state"`
					Severity    string `json:"severity"`
					AlertsCount int    `json:"alertsCount"`
					Timestamps  struct {
						Started time.Time `json:"started"`
					} `json:"timestamps"`
				} `json:"status"`
			} `json:"items"`
		}
		if err := c.gcxJSON(ctx, gctx, &found, args...); err != nil {
			return nil, err
		}
		out := make([]apps.Page, 0, len(found.Items))
		for _, g := range found.Items {
			out = append(out, apps.Page{
				Title: g.Status.Title, Team: g.Spec.Team.Name, Severity: g.Status.Severity,
				State: g.Status.State, Alerts: g.Status.AlertsCount, Since: g.Status.Timestamps.Started,
			})
		}
		sort.SliceStable(out, func(i, k int) bool { return out[i].Since.After(out[k].Since) })
		return out, nil
	})
	return v
}

func (c *Client) Incidents(setting string) []apps.Incident {
	gctx := c.contextFor(setting)
	v, _ := cached(c, key("incidents", gctx), incidentsEvery, func(ctx context.Context) ([]apps.Incident, error) {
		var found []struct {
			Spec struct {
				Title    string    `json:"title"`
				Severity string    `json:"severity"`
				IsDrill  bool      `json:"isDrill"`
				Start    time.Time `json:"incidentStart"`
				Labels   []struct {
					Label string `json:"label"`
				} `json:"labels"`
			} `json:"spec"`
		}
		if err := c.gcxJSON(ctx, gctx, &found, "irm", "incidents", "list", "--status", "active", "--limit", "50"); err != nil {
			return nil, err
		}
		out := make([]apps.Incident, 0, len(found))
		for _, i := range found {
			var labels []string
			for _, l := range i.Spec.Labels {
				if !slices.Contains(labels, l.Label) {
					labels = append(labels, l.Label)
				}
			}
			out = append(out, apps.Incident{Title: i.Spec.Title, Severity: i.Spec.Severity, Labels: labels, Drill: i.Spec.IsDrill, Since: i.Spec.Start})
		}
		sort.SliceStable(out, func(i, k int) bool { return out[i].Since.After(out[k].Since) })
		return out, nil
	})
	return v
}

func (c *Client) SLOs(setting string) []apps.SLO {
	gctx := c.contextFor(setting)
	v, _ := cached(c, key("slos", gctx), slosEvery, func(ctx context.Context) ([]apps.SLO, error) {
		var found []struct {
			Name      string   `json:"name"`
			Status    string   `json:"status"`
			Budget    *float64 `json:"budget"` // null without data
			SLI       float64  `json:"sli"`
			Objective float64  `json:"objective"`
		}
		if err := c.gcxJSON(ctx, gctx, &found, "slo", "definitions", "status"); err != nil {
			return nil, err
		}
		out := make([]apps.SLO, 0, len(found))
		for _, s := range found {
			slo := apps.SLO{Name: s.Name, Status: s.Status, SLI: s.SLI, Objective: s.Objective}
			if s.Budget == nil || strings.EqualFold(s.Status, "NODATA") {
				slo.NoData = true
			} else {
				slo.Budget = *s.Budget
			}
			out = append(out, slo)
		}
		return out, nil
	})
	return v
}
