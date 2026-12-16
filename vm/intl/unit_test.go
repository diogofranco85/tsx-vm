package intl

import (
	"strings"
	"testing"
)

func TestRounding(t *testing.T) {
	cases := []struct {
		in   float64
		frac int
		mode string
		want string
	}{
		{1.005, 2, "halfExpand", "1.01"}, // the shortest decimal of the double, as ICU
		{2.5, 0, "halfEven", "2"}, {3.5, 0, "halfEven", "4"}, {-2.5, 0, "halfExpand", "3"},
		{-2.55, 1, "floor", "2.6"}, {-2.55, 1, "ceil", "2.5"}, {2.51, 1, "trunc", "2.5"},
		{0.0004, 3, "expand", "0.001"}, {999.96, 1, "halfExpand", "1000.0"}, {0.5, 0, "halfTrunc", "0"},
	}
	for _, c := range cases {
		i, f := decFromFloat(c.in).roundFrac(c.frac, c.mode).intFrac()
		for len(f) < c.frac {
			f += "0"
		}
		got := i
		if f != "" {
			got += "." + f
		}
		if got != c.want {
			t.Errorf("round(%v, %d, %s) = %s, want %s", c.in, c.frac, c.mode, got, c.want)
		}
	}
}

func TestLocaleNegotiation(t *testing.T) {
	cases := map[string]string{
		"pt": "pt", "pt-BR": "pt-BR", "pt-PT": "pt-PT", "en-IN": "en", "en-GB": "en-GB", "de-AT": "de",
		"zh-Hans": "zh-Hans", "zh-Hant": "en-US", "tlh": "en-US", "fr-CA": "fr", "ja-JP": "ja-JP",
	}
	for in, want := range cases {
		r, err := Resolve([]string{in}, "en-US")
		if err != nil {
			t.Fatal(err)
		}
		if r.Base != want {
			t.Errorf("Resolve(%q) = %q, want %q", in, r.Base, want)
		}
	}
	if got, err := Canonicalize([]string{"xx-YY"}); err != nil || len(got) != 1 || got[0] != "xx-YY" {
		t.Errorf("Canonicalize(xx-YY) = %v, %v; a well-formed unknown tag is valid", got, err)
	}
	if r, err := Resolve([]string{"xx-YY"}, "en-US"); err != nil || r.Base != "en-US" {
		t.Errorf("Resolve(xx-YY) = %v, %v; want the default", r, err)
	}
	for _, bad := range []string{"", "en_US", "e", "en-", "123"} {
		if _, err := Canonicalize([]string{bad}); err == nil || !strings.Contains(err.Error(), "Incorrect locale information provided") {
			t.Errorf("Canonicalize(%q) = %v, want RangeError", bad, err)
		}
	}
}

func TestSegments(t *testing.T) {
	spec, _ := ResolveSegmenter(nil, nil, "en")
	count := func(s string) int { return len(Segment(spec, s)) / 3 }
	for s, want := range map[string]int{"": 0, "abc": 3, "é": 1, "\U0001F1E7\U0001F1F7\U0001F1E7": 2, "\r\n": 1, "👨‍👩‍👧": 1, "한": 1} {
		if got := count(s); got != want {
			t.Errorf("graphemes of %q = %d, want %d", s, got, want)
		}
	}
	// indices count UTF-16 units
	f := Segment(spec, "a😀b")
	if f[1] != "0" || f[4] != "1" || f[7] != "3" {
		t.Errorf("indices = %q", f)
	}
}

func TestUnknownZoneAndRange(t *testing.T) {
	if _, ok := ValidTimeZone("../etc/passwd"); ok {
		t.Error("a path is not a time zone")
	}
	if name, ok := ValidTimeZone("america/new_york"); !ok || name != "America/New_York" {
		t.Errorf("got %q %v", name, ok)
	}
	spec, _ := ResolveDateTimeFormat([]string{"en"}, nil, "en", "UTC", "any", "date")
	if _, err := DateFormat(spec, 9e15, false); err == nil {
		t.Error("out of range time value must fail")
	}
}
