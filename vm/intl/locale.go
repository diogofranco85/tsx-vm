package intl

import (
	"errors"
	"sort"
	"strings"

	"golang.org/x/text/language"
)

// supported lists, per language, the script its data is written in and the
// regions that resolve to themselves; any other region falls back to the
// bare language (the small-icu behaviour of Node).
var supported = map[string]struct {
	script  string
	regions []string
}{
	"en": {"Latn", []string{"US", "GB"}},
	"pt": {"Latn", []string{"BR", "PT"}},
	"es": {"Latn", []string{"ES"}},
	"fr": {"Latn", []string{"FR"}},
	"de": {"Latn", []string{"DE"}},
	"it": {"Latn", []string{"IT"}},
	"ja": {"Jpan", []string{"JP"}},
	"zh": {"Hans", []string{"CN"}},
	"ru": {"Cyrl", []string{"RU"}},
}

// Resolved is the outcome of locale negotiation.
type Resolved struct {
	Tag  language.Tag // base tag without extensions
	Key  string       // key of the data
	Base string       // "pt-PT"
	Ext  map[string]string
}

// parseTag parses one BCP 47 tag, rejecting what ECMA-402 calls structurally
// invalid.
func parseTag(s string) (language.Tag, error) {
	if s == "" || strings.ContainsAny(s, "_ ") {
		return language.Tag{}, rangeErr("Incorrect locale information provided")
	}
	t, err := language.Parse(s)
	var unknown language.ValueError
	if err != nil && !errors.As(err, &unknown) {
		// A well-formed but unregistered subtag ("xx-YY") is valid in ECMA-402
		// and only falls back during negotiation; a syntax error is not.
		return language.Tag{}, rangeErr("Incorrect locale information provided")
	}
	return t, nil
}

// Canonicalize is Intl.getCanonicalLocales.
func Canonicalize(locales []string) ([]string, error) {
	out := []string{}
	seen := map[string]bool{}
	for _, l := range locales {
		t, err := parseTag(l)
		if err != nil {
			return nil, err
		}
		s := t.String()
		if t.IsRoot() && !strings.EqualFold(l, "und") {
			s = caseTag(l) // x/text drops unknown subtags; keep them, BCP 47 cased
		}
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out, nil
}

// caseTag applies BCP 47 casing to a well-formed tag: language lower, script
// title, region upper, the rest lower.
func caseTag(s string) string {
	parts := strings.Split(strings.ToLower(s), "-")
	for i := 1; i < len(parts); i++ {
		switch p := parts[i]; {
		case len(p) == 1: // an extension or private use: the rest stays lower
			return strings.Join(parts, "-")
		case len(p) == 4 && p[0] >= 'a':
			parts[i] = strings.ToUpper(p[:1]) + p[1:]
		case len(p) == 2 || len(p) == 3 && p[0] <= '9':
			parts[i] = strings.ToUpper(p)
		}
	}
	return strings.Join(parts, "-")
}

// match negotiates one tag against the supported locales.
func match(t language.Tag) (Resolved, bool) {
	if t.IsRoot() { // und, or a tag of unknown subtags: no data, use the default
		return Resolved{}, false
	}
	b, _ := t.Base()
	sup, ok := supported[b.String()]
	if !ok {
		return Resolved{}, false
	}
	if s, c := t.Script(); c == language.Exact && s.String() != sup.script && !(b.String() == "ja" && s.String() == "Jpan") {
		return Resolved{}, false
	}
	base := b.String()
	if s, c := t.Script(); c == language.Exact && b.String() != "ja" {
		base += "-" + s.String()
	}
	key := b.String()
	if r, c := t.Region(); c == language.Exact {
		for _, ok := range sup.regions {
			if r.String() == ok {
				base += "-" + ok
				if ok == "GB" || (ok == "PT" && key == "pt") {
					key += "-" + ok
				}
			}
		}
	}
	tag, _ := language.Parse(base)
	return Resolved{Tag: tag, Key: key, Base: base, Ext: unicodeExt(t)}, true
}

// unicodeKeys are the -u- keywords the formatters read.
var unicodeKeys = []string{"ca", "co", "hc", "kf", "kn", "nu"}

// unicodeExt reads the -u- keywords of a tag; a keyword without a value is
// "true".
func unicodeExt(t language.Tag) map[string]string {
	ext := map[string]string{}
	_, after, ok := strings.Cut(t.String(), "-u-")
	if !ok {
		return ext
	}
	key := ""
	for _, part := range strings.Split(after, "-") {
		if len(part) == 1 { // another extension starts
			break
		}
		if len(part) == 2 {
			key = part
			ext[key] = "true"
			continue
		}
		if key != "" {
			if ext[key] == "true" {
				ext[key] = part
			} else {
				ext[key] += "-" + part
			}
		}
	}
	return ext
}

// Resolve negotiates the requested locales (the first supported wins) and
// falls back to def, then to "en-US".
func Resolve(requested []string, def string) (Resolved, error) {
	for _, l := range requested {
		t, err := parseTag(l)
		if err != nil {
			return Resolved{}, err
		}
		if r, ok := match(t); ok {
			return r, nil
		}
	}
	if t, err := parseTag(def); err == nil {
		if r, ok := match(t); ok {
			return r, nil
		}
	}
	r, _ := match(language.AmericanEnglish)
	return r, nil
}

// Supported is Intl.*.supportedLocalesOf.
func Supported(requested []string) ([]string, error) {
	out := []string{}
	for _, l := range requested {
		t, err := parseTag(l)
		if err != nil {
			return nil, err
		}
		if _, ok := match(t); ok {
			out = append(out, t.String())
		}
	}
	return out, nil
}

// withExt appends the -u- keywords of ext that the formatter used.
func withExt(base string, used map[string]string) string {
	if len(used) == 0 {
		return base
	}
	keys := make([]string, 0, len(used))
	for k := range used {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := base + "-u"
	for _, k := range keys {
		out += "-" + k
		if used[k] != "true" {
			out += "-" + used[k]
		}
	}
	return out
}

// LocaleParts parses a tag for Intl.Locale: language, script, region and the
// keywords. The script and region are "" unless written in the tag.
func LocaleParts(s string) ([]string, error) {
	t, err := parseTag(s)
	if err != nil {
		return nil, err
	}
	b, _ := t.Base()
	out := []string{t.String(), b.String(), "", ""}
	if sc, c := t.Script(); c == language.Exact {
		out[2] = sc.String()
	}
	if r, c := t.Region(); c == language.Exact {
		out[3] = r.String()
	}
	ext := unicodeExt(t)
	for _, k := range unicodeKeys {
		out = append(out, ext[k])
	}
	return out, nil
}

// LocaleBuild builds a tag from its parts (language, script, region, then the
// keywords ca, co, hc, kf, kn, nu), "" for none.
func LocaleBuild(parts []string) (string, error) {
	s := parts[0]
	if parts[1] != "" {
		s += "-" + parts[1]
	}
	if parts[2] != "" {
		s += "-" + parts[2]
	}
	t, err := parseTag(s)
	if err != nil {
		return "", err
	}
	ext := unicodeExt(t)
	for i, k := range unicodeKeys {
		if v := parts[3+i]; v != "" {
			ext[k] = v
		}
	}
	return withKeywords(t, ext).String(), nil
}

// Maximize adds the likely script and region.
func Maximize(s string) (string, error) {
	t, err := parseTag(s)
	if err != nil {
		return "", err
	}
	return likely(t).String(), nil
}

func likely(t language.Tag) language.Tag {
	b, _ := t.Base()
	sc, _ := t.Script()
	r, _ := t.Region()
	out, _ := language.Compose(b, sc, r)
	return withKeywords(out, unicodeExt(t))
}

// withKeywords writes the -u- keywords after a tag; "true" is a bare key.
func withKeywords(t language.Tag, ext map[string]string) language.Tag {
	s := t.String()
	if i := strings.Index(s, "-u-"); i >= 0 {
		s = s[:i]
	}
	sfx := ""
	for _, k := range unicodeKeys {
		if v := ext[k]; v != "" {
			sfx += "-" + k
			if v != "true" {
				sfx += "-" + v
			}
		}
	}
	if sfx != "" {
		s += "-u" + sfx
	}
	out, err := language.Parse(s)
	if err != nil {
		return t
	}
	return out
}

// Minimize removes the script and region the likely subtags imply.
func Minimize(s string) (string, error) {
	t, err := parseTag(s)
	if err != nil {
		return "", err
	}
	full := likely(t)
	b, _ := full.Base()
	sc, _ := full.Script()
	r, _ := full.Region()
	same := func(c language.Tag) bool {
		return c.String() != "" && likelyBase(c) == likelyBase(full)
	}
	var out language.Tag
	for _, parts := range [][]interface{}{{b}, {b, r}, {b, sc}} {
		c, err := language.Compose(parts...)
		if err == nil && same(c) {
			out = c
			break
		}
	}
	if out == (language.Tag{}) {
		out = full
	}
	return withKeywords(out, unicodeExt(t)).String(), nil
}

func likelyBase(t language.Tag) string {
	b, _ := t.Base()
	sc, _ := t.Script()
	r, _ := t.Region()
	return b.String() + "-" + sc.String() + "-" + r.String()
}
