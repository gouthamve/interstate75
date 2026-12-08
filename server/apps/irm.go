package apps

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/gouthamve/interstate75/server/canvas"
)

type pagesSettings struct {
	grafanaSettings `yaml:",inline"`
	// Teams are OnCall teams by name, like Team Checkout.
	Teams []string `yaml:"teams"`
	// Mine is the alert groups for whoever gcx is logged in as.
	Mine bool `yaml:"mine"`
	// WhenOnCall, if given, are schedules: the screen only turns urgent
	// while User is on call on one of them.
	WhenOnCall []string `yaml:"when_on_call"`
	// User is who is on call, by email; whoever gcx is logged in as if
	// left out.
	User string `yaml:"user"`
}

func (s pagesSettings) Check() error {
	if len(s.Teams) == 0 && !s.Mine {
		return errors.New("say whose pages to show: teams: [Team Checkout], or mine: true")
	}
	return nil
}

// pages shows OnCall alert groups that are firing or acknowledged, most
// recent first. It is urgent while any is firing.
type pages struct {
	env     Env
	s       pagesSettings
	elapsed float64
}

func newPages(env Env, s pagesSettings) App { return &pages{env: env, s: s} }

func (a *pages) all() []Page { return a.env.grafana().Pages(a.s.Context, a.s.Teams, a.s.Mine) }

func (a *pages) Status() Status {
	all := a.all()
	if len(all) == 0 {
		return Hidden
	}
	for _, p := range all {
		if p.State == "firing" {
			if a.onCall() {
				return Urgent
			}
			break
		}
	}
	return Normal
}

// onCall says whether pages should interrupt: always, unless the screen
// is set to only while on call.
func (a *pages) onCall() bool {
	if len(a.s.WhenOnCall) == 0 {
		return true
	}
	_, _, onNow, _, _ := onCall(a.env, a.s.Context, a.s.WhenOnCall, a.s.me(a.env, a.s.User))
	return onNow
}

func pageColour(state string) uint32 {
	switch state {
	case "firing":
		return red
	case "acknowledged":
		return amber
	}
	return blue
}

func (a *pages) Step(dt float64, f *canvas.Frame) {
	a.elapsed += dt
	all := a.all()
	now := a.env.now()
	if a.env.Overlay {
		var titles []string
		for _, p := range all {
			if p.State == "firing" {
				titles = append(titles, p.Title)
			}
		}
		if len(titles) > 0 {
			Banner(f, "PAGE: "+strings.Join(titles, " / "), red, now)
		}
		return
	}
	f.Fill(0)
	switch {
	case all == nil:
		paragraph(f, 0, f.H, asking, grey)
		return
	case len(all) == 0:
		paragraph(f, 0, f.H, "NO PAGES", green)
		return
	}
	countColour := amber
	rows := make([]row, len(all))
	for i, p := range all {
		if p.State == "firing" {
			countColour = red
		}
		detail := ago(now.Sub(p.Since))
		if p.Alerts > 1 {
			detail += fmt.Sprintf(" x%d", p.Alerts)
		}
		if p.Team != "" {
			detail += " " + p.Team
		}
		rows[i] = row{mark: pageColour(p.State), text: p.Title, detail: detail}
	}
	list(f, heading(f, "PAGES", strconv.Itoa(len(all)), a.env.colour(a.s.Color), countColour), rows, a.elapsed)
}

type incidentsSettings struct {
	grafanaSettings `yaml:",inline"`
	// Labels picks incidents with any of these labels, like team:checkout.
	Labels []string `yaml:"labels"`
	// Severities picks incidents of these severities, like [Critical, Major].
	Severities []string `yaml:"severities"`
	// Drills are left out unless this is set.
	Drills bool `yaml:"drills"`
}

// incidents shows the open IRM incidents, most recent first.
type incidents struct {
	env     Env
	s       incidentsSettings
	elapsed float64
	picked  derived[Incident, []Incident]
}

func newIncidents(env Env, s incidentsSettings) App { return &incidents{env: env, s: s} }

func (a *incidents) open() []Incident {
	return a.picked.of(a.env.grafana().Incidents(a.s.Context), func(all []Incident) []Incident {
		if all == nil {
			return nil
		}
		out := []Incident{}
		for _, in := range all {
			if (in.Drill && !a.s.Drills) || !oneOf(a.s.Severities, in.Severity) {
				continue
			}
			labelled := len(a.s.Labels) == 0
			for _, l := range in.Labels {
				labelled = labelled || oneOf(a.s.Labels, l)
			}
			if labelled {
				out = append(out, in)
			}
		}
		return out
	})
}

func (a *incidents) Status() Status {
	if len(a.open()) == 0 {
		return Hidden
	}
	return Normal
}

func incidentColour(severity string) uint32 {
	switch strings.ToLower(severity) {
	case "critical":
		return red
	case "major":
		return amber
	case "minor":
		return yellow
	}
	return blue
}

func (a *incidents) Step(dt float64, f *canvas.Frame) {
	a.elapsed += dt
	open := a.open()
	now := a.env.now()
	if a.env.Overlay {
		var titles []string
		for _, in := range open {
			titles = append(titles, in.Title)
		}
		if len(titles) > 0 {
			Banner(f, "INCIDENT: "+strings.Join(titles, " / "), incidentColour(open[0].Severity), now)
		}
		return
	}
	f.Fill(0)
	switch {
	case open == nil:
		paragraph(f, 0, f.H, asking, grey)
		return
	case len(open) == 0:
		paragraph(f, 0, f.H, "NO INCIDENTS", green)
		return
	}
	rows := make([]row, len(open))
	for i, in := range open {
		rows[i] = row{mark: incidentColour(in.Severity), text: in.Title, detail: in.Severity + " " + ago(now.Sub(in.Since))}
	}
	list(f, heading(f, "INCIDENTS", strconv.Itoa(len(open)), a.env.colour(a.s.Color), grey), rows, a.elapsed)
}
