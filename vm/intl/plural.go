package intl

import (
	"sort"
	"strconv"

	"golang.org/x/text/feature/plural"
	"golang.org/x/text/language"
)

var formNames = map[plural.Form]string{
	plural.Zero: "zero", plural.One: "one", plural.Two: "two",
	plural.Few: "few", plural.Many: "many", plural.Other: "other",
}

// pluralOf is the CLDR plural category of the number written as int and frac
// digits (the digits shown, trailing zeros included).
func pluralOf(tag language.Tag, ordinal bool, intDigits, frac string) string {
	if len(intDigits) > 18 {
		intDigits = intDigits[len(intDigits)-18:]
	}
	i, _ := strconv.Atoi(intDigits)
	v := len(frac)
	f, t, w := 0, 0, 0
	if v > 0 {
		trim := frac
		for len(trim) > 0 && trim[len(trim)-1] == '0' {
			trim = trim[:len(trim)-1]
		}
		w = len(trim)
		if len(frac) > 18 {
			frac = frac[:18]
			v = 18
		}
		f, _ = strconv.Atoi(frac)
		if trim != "" {
			if len(trim) > 18 {
				trim = trim[:18]
			}
			t, _ = strconv.Atoi(trim)
		}
	}
	rules := plural.Cardinal
	if ordinal {
		rules = plural.Ordinal
	}
	form := formNames[rules.MatchPlural(tag, i, v, w, f, t)]
	// CLDR 38 added "many" for whole millions in these languages
	if form == "other" && !ordinal && v == 0 && i != 0 && i%1000000 == 0 && len(intDigits) <= 18 {
		if b, _ := tag.Base(); b.String() == "es" || b.String() == "fr" || b.String() == "it" || b.String() == "pt" {
			return "many"
		}
	}
	return form
}

// pluralOfDec is pluralOf for a decimal, as many digits as it has.
func pluralOfDec(tag language.Tag, ordinal bool, x dec) string {
	i, f := x.intFrac()
	return pluralOf(tag, ordinal, i, f)
}

// PluralCategories lists the categories a locale uses, sorted.
func PluralCategories(tag language.Tag, ordinal bool) []string {
	seen := map[string]bool{"other": true}
	for n := 0; n <= 1200; n++ {
		seen[pluralOf(tag, ordinal, strconv.Itoa(n), "")] = true
	}
	for _, n := range []string{"1000000", "2000000", "10000000"} {
		seen[pluralOf(tag, ordinal, n, "")] = true
	}
	for _, f := range []string{"1", "5", "0", "00", "50"} {
		for _, n := range []string{"0", "1", "2", "5"} {
			seen[pluralOf(tag, ordinal, n, f)] = true
		}
	}
	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// pluralFor picks the category of a spec's rules for the number x written the
// way a formatter shows it.
func (r Resolved) plural(x dec) string { return pluralOfDec(r.Tag, false, x) }

func mustTag(s string) language.Tag {
	t, err := language.Parse(s)
	if err != nil {
		return language.AmericanEnglish
	}
	return t
}
