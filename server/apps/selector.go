package apps

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// selector picks things by their labels, written the way Prometheus
// writes them: {cluster!="eu-1", namespace=~"checkout-.*"}. Every matcher
// has to hold; a label that is missing counts as empty.
type selector []matcher

type matcher struct {
	label, op, value string
	re               *regexp.Regexp // for =~ and !~, matching the whole value
}

func parseSelector(s string) (selector, error) {
	rest := strings.TrimSpace(s)
	if strings.HasPrefix(rest, "{") {
		if !strings.HasSuffix(rest, "}") {
			return nil, fmt.Errorf("%q has no closing }", s)
		}
		rest = rest[1 : len(rest)-1]
	}
	var sel selector
	for {
		rest = strings.TrimLeft(rest, " \t\n,")
		if rest == "" {
			return sel, nil
		}
		n := 0
		for n < len(rest) && (rest[n] == '_' || 'a' <= rest[n]|0x20 && rest[n]|0x20 <= 'z' || n > 0 && '0' <= rest[n] && rest[n] <= '9') {
			n++
		}
		if n == 0 {
			return nil, fmt.Errorf("%q: expected a label name at %q", s, rest)
		}
		m := matcher{label: rest[:n]}
		rest = strings.TrimLeft(rest[n:], " \t")
		for _, op := range []string{"=~", "!~", "!=", "="} {
			if strings.HasPrefix(rest, op) {
				m.op, rest = op, strings.TrimLeft(rest[len(op):], " \t")
				break
			}
		}
		if m.op == "" {
			return nil, fmt.Errorf("%q: expected =, !=, =~ or !~ after %s", s, m.label)
		}
		end := quoted(rest)
		if end < 0 {
			return nil, fmt.Errorf("%q: the value of %s must be in double quotes", s, m.label)
		}
		v, err := strconv.Unquote(rest[:end])
		if err != nil {
			return nil, fmt.Errorf("%q: the value of %s: %v", s, m.label, err)
		}
		m.value, rest = v, strings.TrimLeft(rest[end:], " \t")
		if m.op == "=~" || m.op == "!~" {
			if m.re, err = regexp.Compile("^(?:" + v + ")$"); err != nil {
				return nil, fmt.Errorf("%q: %q is not a regular expression: %v", s, v, err)
			}
		}
		sel = append(sel, m)
		if rest != "" && rest[0] != ',' {
			return nil, fmt.Errorf("%q: expected a comma at %q", s, rest)
		}
	}
}

// quoted returns where the double- or back-quoted string at the start of
// s ends, or -1.
func quoted(s string) int {
	if s == "" || (s[0] != '"' && s[0] != '`') {
		return -1
	}
	for i := 1; i < len(s); i++ {
		switch {
		case s[i] == '\\' && s[0] == '"':
			i++
		case s[i] == s[0]:
			return i + 1
		}
	}
	return -1
}

func (sel selector) matches(labels map[string]string) bool {
	for _, m := range sel {
		v := labels[m.label]
		var ok bool
		switch m.op {
		case "=":
			ok = v == m.value
		case "!=":
			ok = v != m.value
		case "=~":
			ok = m.re.MatchString(v)
		case "!~":
			ok = !m.re.MatchString(v)
		}
		if !ok {
			return false
		}
	}
	return true
}
