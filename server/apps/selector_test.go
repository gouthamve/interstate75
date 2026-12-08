package apps

import "testing"

func TestSelector(t *testing.T) {
	labels := map[string]string{"cluster": "eu-1", "namespace": "checkout-1", "team": `a"b`}
	for s, want := range map[string]bool{
		``:                  true,
		`{}`:                true,
		`{cluster="eu-1"}`:  true,
		`{cluster!="eu-1"}`: false,
		` { cluster != "us-1" , namespace=~"checkout-.*", } `: true,
		`cluster=~"eu"`:               false, // the whole value
		`{namespace!~"checkout-.*"}`:  false,
		`{missing=""}`:                true,
		`{missing!=""}`:               false,
		`{team="a\"b"}`:               true,
		"{namespace=~`checkout-\\d`}": true,
	} {
		sel, err := parseSelector(s)
		if err != nil {
			t.Errorf("%s: %v", s, err)
			continue
		}
		if got := sel.matches(labels); got != want {
			t.Errorf("%s: matches %v, want %v", s, got, want)
		}
	}
	for _, bad := range []string{`{cluster="eu-1"`, `{cluster}`, `{cluster=eu-1}`, `{cluster="eu-1" namespace="x"}`, `{="x"}`, `{cluster=~"("}`, `{cluster="eu-1}`} {
		if _, err := parseSelector(bad); err == nil {
			t.Errorf("%s was accepted", bad)
		}
	}
}
