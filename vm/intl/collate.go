package intl

import (
	"strings"
	"sync"
	"unicode"

	"golang.org/x/text/collate"
	"golang.org/x/text/language"
)

type collator struct {
	mu                      sync.Mutex
	c, ignoreCase           *collate.Collator
	upperFirst, ignorePunct bool
	caseLevel               bool
}

var (
	colMu    sync.Mutex
	colCache = map[string]*collator{}
)

// ResolveCollator is the constructor of Intl.Collator.
func ResolveCollator(locales, opts []string, def string) (string, error) {
	r, err := resolveCollation(locales, def)
	if err != nil {
		return "", err
	}
	in := input{pairs(opts), "Collator"}
	if _, err := in.str("usage", []string{"sort", "search"}, "sort"); err != nil {
		return "", err
	}
	sens, err := in.str("sensitivity", []string{"base", "accent", "case", "variant"}, "variant")
	if err != nil {
		return "", err
	}
	used := map[string]string{}
	numeric := false
	if v, ok := in.boolean("numeric"); ok {
		numeric = v
	} else if r.Ext["kn"] == "true" {
		numeric, used["kn"] = true, "true"
	}
	cf, err := in.str("caseFirst", []string{"upper", "lower", "false"}, "")
	if err != nil {
		return "", err
	}
	if cf == "" {
		cf = "false"
		if v := r.Ext["kf"]; v == "upper" || v == "lower" || v == "false" {
			cf, used["kf"] = v, v
		}
	}
	ip := false
	if v, ok := in.boolean("ignorePunctuation"); ok {
		ip = v
	}
	coll := "default"
	if v := r.Ext["co"]; v != "" && v != "standard" && v != "search" {
		coll, used["co"] = v, v
	}
	var out pairs
	out.set("locale", withExt(r.Base, used))
	out.set("usage", map[bool]string{true: "search", false: "sort"}[in.p.val("usage") == "search"])
	out.set("sensitivity", sens)
	out.set("ignorePunctuation", boolStr(ip))
	out.set("collation", coll)
	out.set("numeric", boolStr(numeric))
	out.set("caseFirst", cf)
	out.set("$tag", r.Tag.String())
	return encode(out), nil
}

func boolStr(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

func collatorOf(spec string) *collator {
	colMu.Lock()
	defer colMu.Unlock()
	if c, ok := colCache[spec]; ok {
		return c
	}
	p := decode(spec)
	tag := mustTag(p.val("$tag"))
	if co := p.val("collation"); co != "default" {
		if t, err := tag.SetTypeForKey("co", co); err == nil {
			tag = t
		}
	}
	var opts []collate.Option
	switch p.val("sensitivity") {
	case "base":
		opts = append(opts, collate.Loose)
	case "accent":
		opts = append(opts, collate.IgnoreCase)
	case "case":
		opts = append(opts, collate.Loose) // plus the case level, below
	}
	if p.val("numeric") == "true" {
		opts = append(opts, collate.Numeric)
	}
	c := &collator{c: collate.New(tag, opts...), ignorePunct: p.val("ignorePunctuation") == "true", caseLevel: p.val("sensitivity") == "case"}
	if p.val("caseFirst") == "upper" {
		c.upperFirst = true
		c.ignoreCase = collate.New(tag, append(opts, collate.IgnoreCase)...)
	}
	if len(colCache) >= 64 {
		clear(colCache)
	}
	colCache[spec] = c
	return c
}

func stripPunct(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsPunct(r) || unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s)
}

// Compare is Intl.Collator.prototype.compare: -1, 0 or 1.
func Compare(spec, a, b string) int {
	c := collatorOf(spec)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ignorePunct {
		a, b = stripPunct(a), stripPunct(b)
	}
	r := c.c.CompareString(a, b)
	if r == 0 && c.caseLevel {
		// sensitivity "case": primary strength plus the case level, which x/text
		// has no option for; compare the runs of upper and lower case letters
		sa, sb := caseRuns(a), caseRuns(b)
		switch {
		case sa < sb:
			r = -1
		case sa > sb:
			r = 1
		}
		if r != 0 && c.upperFirst {
			r = -r
		}
		return r
	}
	if r != 0 && c.upperFirst && c.ignoreCase.CompareString(a, b) == 0 {
		r = -r
	}
	switch {
	case r < 0:
		return -1
	case r > 0:
		return 1
	}
	return 0
}

// LocaleTag exposes a resolved tag to the callers that need x/text's.
func LocaleTag(spec string) language.Tag { return mustTag(decode(spec).val("$tag")) }

// caseRuns is the shape of the case of s: "a" for a run of lower case
// letters, "b" for upper case ones (lower case sorts first, as ICU's default).
func caseRuns(s string) string {
	var out []byte
	for _, r := range s {
		var c byte
		switch {
		case unicode.IsUpper(r):
			c = 'b'
		case unicode.IsLower(r):
			c = 'a'
		default:
			continue
		}
		if len(out) == 0 || out[len(out)-1] != c {
			out = append(out, c)
		}
	}
	return string(out)
}

var collSupported = func() map[string]bool {
	m := map[string]bool{}
	for _, t := range collate.Supported() {
		b, _ := t.Base()
		m[b.String()] = true
	}
	return m
}()

// resolveCollation negotiates a collator locale: x/text has tailorings for
// languages beyond the eleven with formatting data, so a requested sv or pl
// sorts by its own rules; the others resolve as everywhere else.
func resolveCollation(requested []string, def string) (Resolved, error) {
	for _, l := range requested {
		t, err := parseTag(l)
		if err != nil {
			return Resolved{}, err
		}
		if b, _ := t.Base(); collSupported[b.String()] {
			base := b.String()
			if s, c := t.Script(); c == language.Exact {
				base += "-" + s.String()
			}
			if r, c := t.Region(); c == language.Exact {
				base += "-" + r.String()
			}
			tag, _ := language.Parse(base)
			return Resolved{Tag: tag, Base: base, Ext: unicodeExt(t)}, nil
		}
	}
	return Resolve(requested, def)
}
