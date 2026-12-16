package intl

import (
	"math"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"
	"golang.org/x/text/unicode/norm"
	"sort"
)

// ---- PluralRules ----

// ResolvePluralRules is the constructor of Intl.PluralRules.
func ResolvePluralRules(locales, opts []string, def string) (string, error) {
	r, err := Resolve(locales, def)
	if err != nil {
		return "", err
	}
	in := input{pairs(opts), "PluralRules"}
	typ, err := in.str("type", []string{"cardinal", "ordinal"}, "cardinal")
	if err != nil {
		return "", err
	}
	var out pairs
	out.set("locale", r.Base)
	out.set("type", typ)
	if err := digitOptions(in, &out, 0, 3, false); err != nil {
		return "", err
	}
	out.set("$key", r.Key)
	out.set("$tag", r.Tag.String())
	// a NumberFormat spec with the same digits, for the shown operands
	nf := pairs{"style", "decimal"}
	for _, k := range []string{"minimumIntegerDigits", "minimumFractionDigits", "maximumFractionDigits", "minimumSignificantDigits", "maximumSignificantDigits"} {
		if v, ok := out.get(k); ok {
			nf.set(k, v)
		}
	}
	nfs, err := ResolveNumberFormat([]string{r.Base}, append(nf, "useGrouping", "false"), def)
	if err != nil {
		return "", err
	}
	out.set("$nf", nest(nfs))
	out.set("pluralCategories", strings.Join(PluralCategories(r.Tag, typ == "ordinal"), ","))
	return encode(out), nil
}

// PluralSelect is Intl.PluralRules.prototype.select.
func PluralSelect(spec string, x float64) string {
	p := decode(spec)
	if math.IsNaN(x) || math.IsInf(x, 0) {
		return "other"
	}
	i, f := digitsOf(unnest(p.val("$nf")), x)
	return pluralOf(mustTag(p.val("$tag")), p.val("type") == "ordinal", i, f)
}

// ---- RelativeTimeFormat ----

var rtfUnits = map[string]string{"second": "second", "seconds": "second", "minute": "minute", "minutes": "minute", "hour": "hour", "hours": "hour", "day": "day", "days": "day", "week": "week", "weeks": "week", "month": "month", "months": "month", "quarter": "quarter", "quarters": "quarter", "year": "year", "years": "year"}

// ResolveRelativeTimeFormat is the constructor of Intl.RelativeTimeFormat.
func ResolveRelativeTimeFormat(locales, opts []string, def string) (string, error) {
	r, err := Resolve(locales, def)
	if err != nil {
		return "", err
	}
	in := input{pairs(opts), "RelativeTimeFormat"}
	style, err := in.str("style", []string{"long", "short", "narrow"}, "long")
	if err != nil {
		return "", err
	}
	numeric, err := in.str("numeric", []string{"always", "auto"}, "always")
	if err != nil {
		return "", err
	}
	var out pairs
	out.set("locale", r.Base)
	out.set("style", style)
	out.set("numeric", numeric)
	out.set("numberingSystem", "latn")
	out.set("$key", r.Key)
	out.set("$tag", r.Tag.String())
	nfs, err := ResolveNumberFormat([]string{r.Base}, nil, def)
	if err != nil {
		return "", err
	}
	out.set("$nf", nest(nfs))
	return encode(out), nil
}

// RelativeTime formats value units (parts: type, value, unit triples).
func RelativeTime(spec string, value float64, unit string, parts bool) ([]string, error) {
	p := decode(spec)
	u, ok := rtfUnits[unit]
	if !ok {
		return nil, rangeErr("Invalid unit argument for format() '%s'", unit)
	}
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return nil, rangeErr("Value need to be finite number for Intl.RelativeTimeFormat.prototype.format()")
	}
	loc := DataLocale(p.val("$key"))
	style := p.val("style")
	if p.val("numeric") == "auto" && value == math.Trunc(value) && math.Abs(value) <= 2 {
		if s, ok := loc.Rel[style+"/"+u+"/a/"+strconv.Itoa(int(value))]; ok {
			return relOut([]string{"literal", s, ""}, parts), nil
		}
	}
	dir := "f"
	if value < 0 || math.Signbit(value) {
		dir = "p"
	}
	nf := nfOf(unnest(p.val("$nf")))
	i, f := digitsOf(unnest(p.val("$nf")), math.Abs(value))
	cat := pluralOf(mustTag(p.val("$tag")), false, i, f)
	pat := loc.Rel[style+"/"+u+"/"+dir+"/"+cat]
	if pat == "" {
		pat = loc.Rel[style+"/"+u+"/"+dir+"/other"]
	}
	num := nf.format(decFromFloat(math.Abs(value)))
	var out []string
	for pat != "" {
		if strings.HasPrefix(pat, "{0}") {
			for _, np := range num {
				out = append(out, np.Type, np.Value, u)
			}
			pat = pat[3:]
			continue
		}
		end := strings.Index(pat, "{0}")
		if end < 0 {
			end = len(pat)
		}
		out = append(out, "literal", pat[:end], "")
		pat = pat[end:]
	}
	return relOut(out, parts), nil
}

func relOut(triples []string, parts bool) []string {
	if parts {
		return triples
	}
	var sb strings.Builder
	for i := 1; i < len(triples); i += 3 {
		sb.WriteString(triples[i])
	}
	return []string{sb.String()}
}

// ---- ListFormat ----

// ResolveListFormat is the constructor of Intl.ListFormat.
func ResolveListFormat(locales, opts []string, def string) (string, error) {
	r, err := Resolve(locales, def)
	if err != nil {
		return "", err
	}
	in := input{pairs(opts), "ListFormat"}
	typ, err := in.str("type", []string{"conjunction", "disjunction", "unit"}, "conjunction")
	if err != nil {
		return "", err
	}
	style, err := in.str("style", []string{"long", "short", "narrow"}, "long")
	if err != nil {
		return "", err
	}
	var out pairs
	out.set("locale", r.Base)
	out.set("type", typ)
	out.set("style", style)
	out.set("$key", r.Key)
	return encode(out), nil
}

var esI = regexp.MustCompile(`(?i)^(hi|i)([^aeiouáéíóúü]|$)|^(hi|i)$`)
var esO = regexp.MustCompile(`(?i)^(ho|o|8)`)

// List formats items (parts: type, value pairs).
func List(spec string, items []string, parts bool) []string {
	p := decode(spec)
	seps := DataLocale(p.val("$key")).List[p.val("type")+"/"+p.val("style")]
	var out []string
	add := func(t, v string) { out = append(out, t, v) }
	n := len(items)
	for i, it := range items {
		if i > 0 {
			var s string
			switch {
			case n == 2:
				s = seps[0]
			case i == 1:
				s = seps[1]
			case i == n-1:
				s = seps[3]
			default:
				s = seps[2]
			}
			if p.val("$key") == "es" {
				switch {
				case s == " y " && esI.MatchString(it):
					s = " e "
				case s == " o " && esO.MatchString(it):
					s = " u "
				}
			}
			add("literal", s)
		}
		add("element", it)
	}
	if parts {
		return out
	}
	var sb strings.Builder
	for i := 1; i < len(out); i += 2 {
		sb.WriteString(out[i])
	}
	return []string{sb.String()}
}

// ---- DisplayNames ----

var (
	reRegion = regexp.MustCompile(`^([A-Za-z]{2}|[0-9]{3})$`)
	reScript = regexp.MustCompile(`^[A-Za-z]{4}$`)
)

// ResolveDisplayNames is the constructor of Intl.DisplayNames.
func ResolveDisplayNames(locales, opts []string, def string) (string, error) {
	r, err := Resolve(locales, def)
	if err != nil {
		return "", err
	}
	in := input{pairs(opts), "DisplayNames"}
	style, err := in.str("style", []string{"narrow", "short", "long"}, "long")
	if err != nil {
		return "", err
	}
	typ, ok := in.in("type")
	if !ok {
		return "", typeErr("Required option \"type\" is missing")
	}
	if _, err := in.str("type", []string{"language", "region", "script", "currency"}, ""); err != nil {
		return "", err
	}
	fb, err := in.str("fallback", []string{"code", "none"}, "code")
	if err != nil {
		return "", err
	}
	ld, err := in.str("languageDisplay", []string{"dialect", "standard"}, "dialect")
	if err != nil {
		return "", err
	}
	var out pairs
	out.set("locale", r.Base)
	out.set("style", style)
	out.set("type", typ)
	out.set("fallback", fb)
	if typ == "language" {
		out.set("languageDisplay", ld)
	}
	out.set("$key", r.Key)
	out.set("$tag", r.Tag.String())
	return encode(out), nil
}

// DisplayName is Intl.DisplayNames.prototype.of; ok is false for no name with
// fallback "none".
func DisplayName(spec, code string) (string, bool, error) {
	p := decode(spec)
	dn := &DataLocale(p.val("$key")).DN
	fallback := func(name string) (string, bool, error) {
		if name == "" {
			if p.val("fallback") == "none" {
				return "", false, nil
			}
			return code, true, nil
		}
		return name, true, nil
	}
	switch p.val("type") {
	case "region":
		if !reRegion.MatchString(code) {
			return "", false, rangeErr("Invalid argument: %s", code)
		}
		return fallback(dn.Region[strings.ToUpper(code)])
	case "script":
		if !reScript.MatchString(code) {
			return "", false, rangeErr("Invalid argument: %s", code)
		}
		return fallback(dn.Script[strings.ToUpper(code[:1])+strings.ToLower(code[1:])])
	case "currency":
		if !validCurrency(code) {
			return "", false, rangeErr("Invalid argument: %s", code)
		}
		return fallback(dn.currency(DataLocale(p.val("$key")), strings.ToUpper(code)))
	}
	t, err := language.Parse(code)
	if err != nil || strings.Contains(code, "_") {
		return "", false, rangeErr("Invalid argument: %s", code)
	}
	return fallback(dn.language(t, p.val("languageDisplay") == "standard"))
}

func (DisplayData) currency(l *Locale, code string) string { return l.Num.CurDN[code] }

// language names a tag: the whole tag when the data has it, else the
// language with its script and region in the locale's "{0} ({1})".
func (dn *DisplayData) language(t language.Tag, standard bool) string {
	names := dn.Language
	if standard {
		names = dn.LanguageStd
	}
	if v, ok := names[t.String()]; ok {
		return v
	}
	b, _ := t.Base()
	base := names[b.String()]
	if base == "" {
		return ""
	}
	var extra []string
	if s, c := t.Script(); c == language.Exact {
		extra = append(extra, dn.Script[s.String()])
	}
	if r, c := t.Region(); c == language.Exact {
		if v := dn.Region[r.String()]; v != "" {
			extra = append(extra, v)
		} else {
			extra = append(extra, r.String())
		}
	}
	if len(extra) == 0 {
		return base
	}
	pat := strings.ReplaceAll(strings.ReplaceAll(dn.Pattern, "{0}", base), "{1}", strings.Join(extra, ", "))
	return pat
}

// ---- case mapping and normalization ----

// ToLocaleCase maps the case of s by the rules of locale ("" for the
// language-independent ones).
func ToLocaleCase(s, locale string, upper bool) (string, error) {
	tag := language.Und
	if locale != "" {
		t, err := parseTag(locale)
		if err != nil {
			return "", err
		}
		tag = t
	}
	if upper {
		return cases.Upper(tag).String(s), nil
	}
	return cases.Lower(tag).String(s), nil
}

// Normalize implements String.prototype.normalize.
func Normalize(s, form string) (string, error) {
	switch form {
	case "NFC":
		return norm.NFC.String(s), nil
	case "NFD":
		return norm.NFD.String(s), nil
	case "NFKC":
		return norm.NFKC.String(s), nil
	case "NFKD":
		return norm.NFKD.String(s), nil
	}
	return "", rangeErr("The normalization form should be one of NFC, NFD, NFKC, NFKD.")
}

// ---- supportedValuesOf ----

// SupportedValues is Intl.supportedValuesOf.
func SupportedValues(key string) ([]string, error) {
	switch key {
	case "calendar":
		return []string{"gregory"}, nil
	case "collation":
		return []string{"default"}, nil
	case "numberingSystem":
		return []string{"latn"}, nil
	case "currency":
		var out []string
		for c := range DataLocale("en").Num.Cur {
			out = append(out, c)
		}
		sort.Strings(out)
		return out, nil
	case "unit":
		return Units(), nil
	case "timeZone":
		return append([]string(nil), load().TimeZones...), nil
	}
	return nil, rangeErr("Invalid key : %s", key)
}
