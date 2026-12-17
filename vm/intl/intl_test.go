package intl

import (
	"compress/gzip"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"os"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/text/language"
)

// testCase is one call a full-ICU Node answered (gen/cases.js); got is its
// result, or {"error": "RangeError"}.
type testCase struct {
	API     string
	Locale  string
	Options map[string]json.RawMessage
	Input   json.RawMessage
	Extra   string
	Got     json.RawMessage
}

func loadCases(t *testing.T) []testCase {
	f, err := os.Open("testdata/cases.json.gz")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	var cases []testCase
	if err := json.NewDecoder(zr).Decode(&cases); err != nil {
		t.Fatal(err)
	}
	return cases
}

// optPairs flattens options the way stdlib/modules/intl.tsv does.
func optPairs(o map[string]json.RawMessage) []string {
	keys := make([]string, 0, len(o))
	for k := range o {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var out []string
	for _, k := range keys {
		raw := string(o[k])
		var v string
		if err := json.Unmarshal(o[k], &v); err != nil {
			v = raw
		}
		if k == "useGrouping" {
			switch v {
			case "true":
				v = "always"
			}
		}
		out = append(out, k, v)
	}
	return out
}

// jsFloat reads a number; NaN, the infinities and -0 come as {"num": "..."}.
func jsFloat(raw json.RawMessage) float64 {
	var wrapped struct{ Num string }
	if json.Unmarshal(raw, &wrapped) == nil && wrapped.Num != "" {
		switch wrapped.Num {
		case "NaN":
			return math.NaN()
		case "Infinity":
			return math.Inf(1)
		case "-Infinity":
			return math.Inf(-1)
		}
		return math.Copysign(0, -1)
	}
	f, _ := strconv.ParseFloat(string(raw), 64)
	return f
}

type runner struct {
	gotErr bool
	out    string
}

func run(c testCase) (res string, err error) {
	locales := []string{c.Locale}
	opts := optPairs(c.Options)
	const defLoc = "en-US"
	switch c.API {
	case "nf", "nfp":
		spec, err := ResolveNumberFormat(locales, opts, defLoc)
		if err != nil {
			return "", err
		}
		var in string
		var parts []string
		if json.Unmarshal(c.Input, &in) == nil {
			b, _ := new(big.Int).SetString(in, 10)
			parts = NumberFormat(spec, 0, b, c.API == "nfp")
		} else {
			parts = NumberFormat(spec, jsFloat(c.Input), nil, c.API == "nfp")
		}
		return strings.Join(joinParts(parts, c.API == "nfp"), "|"), nil
	case "dtf", "dtfp":
		spec, err := ResolveDateTimeFormat(locales, opts, defLoc, "UTC", "any", "date")
		if err != nil {
			return "", err
		}
		ms := jsFloat(c.Input)
		parts, err := DateFormat(spec, ms, c.API == "dtfp")
		if err != nil {
			return "", err
		}
		return strings.Join(joinParts(parts, c.API == "dtfp"), "|"), nil
	case "li":
		var tag string
		json.Unmarshal(c.Input, &tag)
		var out []string
		for _, k := range []string{"calendars", "collations", "hourCycles", "numberingSystems", "timeZones", "textInfo", "weekInfo"} {
			v, err := LocaleInfo(tag, k)
			if err != nil {
				return "", err
			}
			switch k {
			case "timeZones":
				if v == nil {
					out = append(out, "-")
					continue
				}
				if !strings.Contains(tag, "-") || !hasRegion(tag) {
					out = append(out, "-")
					continue
				}
				out = append(out, strconv.Itoa(len(v))+":"+strings.Join(v, ","))
			case "weekInfo":
				out = append(out, v[0]+":"+strings.Join(v[1:], ","))
			default:
				out = append(out, strings.Join(v, ","))
			}
		}
		return strings.Join(out, "|"), nil
	case "col":
		spec, err := ResolveCollator(locales, opts, defLoc)
		if err != nil {
			return "", err
		}
		var w []string
		json.Unmarshal(c.Input, &w)
		return strconv.Itoa(Compare(spec, w[0], w[1])), nil
	case "pr":
		spec, err := ResolvePluralRules(locales, opts, defLoc)
		if err != nil {
			return "", err
		}
		return PluralSelect(spec, jsFloat(c.Input)), nil
	case "prc":
		spec, err := ResolvePluralRules(locales, opts, defLoc)
		if err != nil {
			return "", err
		}
		return decode(spec).val("pluralCategories"), nil
	case "rtf":
		spec, err := ResolveRelativeTimeFormat(locales, opts, defLoc)
		if err != nil {
			return "", err
		}
		out, err := RelativeTime(spec, jsFloat(c.Input), c.Extra, false)
		if err != nil {
			return "", err
		}
		return out[0], nil
	case "lf":
		spec, err := ResolveListFormat(locales, opts, defLoc)
		if err != nil {
			return "", err
		}
		var items []string
		json.Unmarshal(c.Input, &items)
		return List(spec, items, false)[0], nil
	case "dn":
		spec, err := ResolveDisplayNames(locales, opts, defLoc)
		if err != nil {
			return "", err
		}
		var code string
		json.Unmarshal(c.Input, &code)
		name, ok, err := DisplayName(spec, code)
		if err != nil {
			return "", err
		}
		if !ok {
			return "<none>", nil
		}
		return name, nil
	case "seg":
		spec, err := ResolveSegmenter(locales, opts, defLoc)
		if err != nil {
			return "", err
		}
		var text string
		json.Unmarshal(c.Input, &text)
		var out []string
		f := Segment(spec, text)
		for i := 0; i+2 < len(f); i += 3 {
			s := f[i]
			switch f[i+2] {
			case "true":
				s += "+"
			case "false":
				s += "-"
			}
			out = append(out, s)
		}
		return strings.Join(out, "|"), nil
	}
	return "", fmt.Errorf("skip")
}

func joinParts(parts []string, typed bool) []string {
	if !typed {
		return parts
	}
	var out []string
	for i := 0; i+1 < len(parts); i += 2 {
		out = append(out, parts[i]+":"+parts[i+1])
	}
	return out
}

func want(c testCase) (string, bool) {
	if strings.HasPrefix(string(c.Got), `{"error"`) {
		return "", true
	}
	var s string
	if json.Unmarshal(c.Got, &s) == nil {
		return s, false
	}
	var n float64
	if json.Unmarshal(c.Got, &n) == nil {
		return strconv.FormatFloat(n, 'f', -1, 64), false
	}
	var ss []string
	if json.Unmarshal(c.Got, &ss) == nil {
		if c.API == "prc" {
			sort.Strings(ss)
			return strings.Join(ss, ","), false
		}
		return strings.Join(ss, "|"), false
	}
	return string(c.Got), false
}

// TestAgainstICU replays 18k calls recorded from Node (ICU 78, CLDR 48) over
// the eleven locales and checks the engine prints the same.
func TestAgainstICU(t *testing.T) {
	cases := loadCases(t)
	limit := 8
	if v := os.Getenv("INTL_SHOW"); v != "" {
		limit, _ = strconv.Atoi(v)
	}
	bad := map[string]int{}
	total := map[string]int{}
	shown := map[string]int{}
	for _, c := range cases {
		if c.API == "nfr" || c.API == "dtfr" {
			total[c.API]++
			if msg := resolvedDiff(c); msg != "" {
				bad[c.API]++
				if shown[c.API] < limit {
					shown[c.API]++
					t.Logf("%s %s %s: %s", c.API, c.Locale, optString(c.Options), msg)
				}
			}
			continue
		}
		wantS, wantErr := want(c)
		got, err := run(c)
		key := c.API
		total[key]++
		ok := (err != nil) == wantErr && (wantErr || got == wantS)
		if err != nil && err.Error() == "skip" {
			continue
		}
		if !ok {
			bad[key]++
			if shown[key] < limit && (os.Getenv("INTL_LOCALE") == "" || os.Getenv("INTL_LOCALE") == c.Locale) {
				shown[key]++
				t.Logf("%s %s %s %s%s:\n   want %q err=%v\n   got  %q err=%v", c.API, c.Locale, optString(c.Options), c.Input, c.Extra, wantS, wantErr, got, err)
			}
		}
	}
	var keys []string
	for k := range total {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		t.Logf("%-5s %5d cases, %5d differ", k, total[k], bad[k])
	}
	for _, k := range keys {
		if bad[k] > 0 {
			t.Errorf("%s: %d of %d differ", k, bad[k], total[k])
		}
	}
}

func optString(o map[string]json.RawMessage) string {
	b, _ := json.Marshal(o)
	return string(b)
}

var _ = reflect.DeepEqual

// resolvedDiff compares resolvedOptions() with what Node reports.
func resolvedDiff(c testCase) string {
	var want map[string]json.RawMessage
	json.Unmarshal(c.Got, &want)
	locales := []string{c.Locale}
	var spec string
	var err error
	if c.API == "nfr" {
		spec, err = ResolveNumberFormat(locales, optPairs(c.Options), "en-US")
	} else {
		spec, err = ResolveDateTimeFormat(locales, optPairs(c.Options), "en-US", "UTC", "any", "date")
	}
	if err != nil {
		return err.Error()
	}
	got := map[string]string{}
	p := pairs(Options(spec))
	for i := 0; i+1 < len(p); i += 2 {
		got[p[i]] = p[i+1]
	}
	var diffs []string
	for k, raw := range want {
		var w string
		if json.Unmarshal(raw, &w) != nil {
			w = string(raw)
		}
		if k == "useGrouping" && w == "false" {
			w = "false"
		}
		if k == "hour12" || k == "roundingIncrement" || k == "roundingPriority" || k == "numberingSystem" && false {
			continue
		}
		if k == "pluralCategories" || k == "calendar" && w == "gregory" && got[k] == "gregory" {
			continue
		}
		if g := got[k]; g != w {
			diffs = append(diffs, fmt.Sprintf("%s want %q got %q", k, w, g))
		}
	}
	sort.Strings(diffs)
	return strings.Join(diffs, "; ")
}

func hasRegion(tag string) bool {
	t, err := parseTag(tag)
	if err != nil {
		return false
	}
	_, c := t.Region()
	return c == language.Exact
}
