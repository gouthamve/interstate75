package apps

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/gouthamve/interstate75/server/canvas"
)

type sloSettings struct {
	grafanaSettings `yaml:",inline"`
	// SLOs picks SLOs by name: regular expressions matching anywhere in
	// it, like "Checkout.*Errors".
	SLOs []string `yaml:"slos"`
}

func (s sloSettings) Check() error {
	if len(s.SLOs) == 0 {
		return errors.New(`slos is missing: give the SLOs to show, by name, like ["Checkout.*Errors"]`)
	}
	_, err := patterns("slos", s.SLOs, true)
	return err
}

// slo shows how much error budget some SLOs have left: those breaching
// first, then the rest by what they have left, the least first, and last
// those without data.
type slo struct {
	env     Env
	s       sloSettings
	names   []*regexp.Regexp
	elapsed float64
	picked  derived[SLO, []SLO]
}

func newSLO(env Env, s sloSettings) App {
	names, _ := patterns("slos", s.SLOs, true) // checked already
	return &slo{env: env, s: s, names: names}
}

func (a *slo) shown() []SLO {
	return a.picked.of(a.env.grafana().SLOs(a.s.Context), func(all []SLO) []SLO {
		if all == nil {
			return nil
		}
		out := []SLO{}
		for _, s := range all {
			if matchesAny(a.names, s.Name) {
				out = append(out, s)
			}
		}
		slices.SortStableFunc(out, func(x, y SLO) int {
			if rx, ry := sloRank(x), sloRank(y); rx != ry {
				return rx - ry
			}
			if x.Budget != y.Budget {
				if x.Budget < y.Budget {
					return -1
				}
				return 1
			}
			return strings.Compare(x.Name, y.Name)
		})
		return out
	})
}

func (a *slo) Status() Status {
	if len(a.shown()) == 0 {
		return Hidden
	}
	return Normal
}

func breaching(s SLO) bool {
	return !s.NoData && (s.Budget <= 0 || strings.EqualFold(s.Status, "BREACHING"))
}

// sloRank orders SLOs: breaching, then the rest, then those without data.
func sloRank(s SLO) int {
	switch {
	case breaching(s):
		return 0
	case s.NoData:
		return 2
	}
	return 1
}

func budgetColour(s SLO) uint32 {
	switch {
	case breaching(s):
		return red
	case s.Budget < 0.5:
		return amber
	}
	return green
}

func (a *slo) Step(dt float64, f *canvas.Frame) {
	a.elapsed += dt
	shown := a.shown()
	if a.env.Overlay {
		var bad []string
		for _, s := range shown {
			if breaching(s) {
				bad = append(bad, s.Name)
			}
		}
		if len(bad) > 0 {
			Banner(f, "SLO BREACHING: "+strings.Join(bad, " / "), red, a.env.now())
		}
		return
	}
	f.Fill(0)
	switch {
	case shown == nil:
		paragraph(f, 0, f.H, asking, grey)
		return
	case len(shown) == 0:
		paragraph(f, 0, f.H, "NO SUCH SLOS", grey)
		return
	}
	bad := 0
	rows := make([]row, len(shown))
	for i, s := range shown {
		if breaching(s) {
			bad++
		}
		if s.NoData {
			rows[i] = row{mark: dimGrey, text: s.Name, colour: grey, detail: "no data"}
			continue
		}
		colour := budgetColour(s)
		rows[i] = row{mark: colour, text: s.Name, gauge: &gauge{
			share: s.Budget, colour: colour, label: fmt.Sprintf("%d%%", int(math.Round(s.Budget*100))),
		}}
	}
	right, rightColour := strconv.Itoa(len(shown)), grey
	if bad > 0 {
		right, rightColour = fmt.Sprintf("%d BAD", bad), red
	}
	list(f, heading(f, "SLOS", right, a.env.colour(a.s.Color), rightColour), rows, a.elapsed)
}
