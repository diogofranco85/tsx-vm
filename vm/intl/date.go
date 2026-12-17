package intl

import (
	"math"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

type dateFormat struct {
	loc     *Locale
	res     Resolved
	zone    *zone
	pattern string
	req     pairs
	hc      string
	zoneFmt string
}

var dateFields = []string{"weekday", "era", "year", "month", "day", "dayPeriod", "hour", "minute", "second", "fractionalSecondDigits", "timeZoneName"}

// ResolveDateTimeFormat is the constructor of Intl.DateTimeFormat (and what
// toLocaleString and friends build). required and defaults are those of
// ECMA-402's ToDateTimeOptions: "date", "time", "any" and "date", "time",
// "all".
func ResolveDateTimeFormat(locales, opts []string, defLocale, defZone, required, defaults string) (string, error) {
	r, err := Resolve(locales, defLocale)
	if err != nil {
		return "", err
	}
	in := input{pairs(opts), "DateTimeFormat"}
	loc := DataLocale(r.Key)
	var out pairs
	cal, err := in.str("calendar", nil, "gregory")
	if err != nil {
		return "", err
	}
	if cal != "gregory" && cal != "iso8601" {
		cal = "gregory" // other calendars are not supported
	}
	used := map[string]string{}
	h12, has12 := in.boolean("hour12")
	hcOpt, err := in.str("hourCycle", []string{"h11", "h12", "h23", "h24"}, "")
	if err != nil {
		return "", err
	}
	hc := ""
	switch {
	case has12:
		hc = "h23"
		if h12 {
			hc = "h12"
			if loc.Date.H12 == "K" {
				hc = "h11"
			}
		}
	case hcOpt != "":
		hc = hcOpt
	default:
		if v := r.Ext["hc"]; v == "h11" || v == "h12" || v == "h23" || v == "h24" {
			hc = v
			used["hc"] = v
		}
	}
	if hc == "" {
		hc = loc.Date.Hc
		if hc == "h12" && loc.Date.H12 == "K" {
			hc = "h11"
		}
	}
	tzName, ok := in.in("timeZone")
	if !ok {
		tzName = defZone
	}
	z, err := lookupZone(tzName)
	if err != nil {
		return "", err
	}
	// ToDateTimeOptions
	need := true
	for _, f := range dateFields {
		if in.has(f) {
			switch f {
			case "weekday", "year", "month", "day":
				if required != "time" {
					need = false
				}
			case "dayPeriod", "hour", "minute", "second", "fractionalSecondDigits":
				if required != "date" {
					need = false
				}
			}
		}
	}
	ds, err := in.str("dateStyle", []string{"full", "long", "medium", "short"}, "")
	if err != nil {
		return "", err
	}
	ts, err := in.str("timeStyle", []string{"full", "long", "medium", "short"}, "")
	if err != nil {
		return "", err
	}
	if ds != "" || ts != "" {
		need = false
		for _, f := range dateFields {
			if in.has(f) {
				return "", typeErr("Can't set option %s when %s is used", f, map[bool]string{true: "dateStyle", false: "timeStyle"}[ds != ""])
			}
		}
		if required == "date" && ts != "" {
			return "", typeErr("Invalid option : timeStyle")
		}
		if required == "time" && ds != "" {
			return "", typeErr("Invalid option : dateStyle")
		}
	}
	get := func(k string, allowed []string) (string, error) { return in.str(k, allowed, "") }
	num2 := []string{"numeric", "2-digit"}
	text3 := []string{"narrow", "short", "long"}
	fields := map[string]string{}
	for _, f := range []struct {
		k  string
		ok []string
	}{
		{"weekday", text3}, {"era", text3}, {"year", num2}, {"month", append([]string{"numeric", "2-digit"}, text3...)},
		{"day", num2}, {"dayPeriod", text3}, {"hour", num2}, {"minute", num2}, {"second", num2},
		{"timeZoneName", []string{"short", "long", "shortOffset", "longOffset", "shortGeneric", "longGeneric"}},
	} {
		v, err := get(f.k, f.ok)
		if err != nil {
			return "", err
		}
		fields[f.k] = v
	}
	fsd, hasFsd, err := in.num("fractionalSecondDigits", 1, 3)
	if err != nil {
		return "", err
	}
	if need {
		if defaults != "time" {
			fields["year"], fields["month"], fields["day"] = "numeric", "numeric", "numeric"
		}
		if defaults != "date" {
			fields["hour"], fields["minute"], fields["second"] = "numeric", "numeric", "numeric"
		}
	}
	out.set("locale", withExt(r.Base, used))
	out.set("calendar", cal)
	out.set("numberingSystem", "latn")
	out.set("timeZone", z.name)
	hasHour := fields["hour"] != "" || ts != ""
	if hasHour {
		out.set("hourCycle", hc)
		out.set("hour12", strconv.FormatBool(hc == "h11" || hc == "h12"))
	}
	for _, k := range dateFields {
		if v := fields[k]; v != "" {
			out.set(k, v)
		}
	}
	if hasFsd {
		out.set("fractionalSecondDigits", strconv.Itoa(fsd))
	}
	if ds != "" {
		out.set("dateStyle", ds)
	}
	if ts != "" {
		out.set("timeStyle", ts)
	}
	out.set("$key", r.Key)
	out.set("$tag", r.Tag.String())
	out.set("$hc", hc)
	return encode(widths(out)), nil
}

// widths rewrites the numeric fields of the options to the width the pattern
// prints (resolvedOptions says "2-digit" where the locale pads).
func widths(p pairs) pairs {
	var extra []string
	d := &dateFormat{loc: DataLocale(p.val("$key")), req: p, hc: p.val("$hc")}
	d.res = Resolved{Key: p.val("$key")}
	pat := d.build()
	runs := func(letters string) int {
		var n int
		for i := 0; i < len(pat); {
			if pat[i] == '\'' {
				i++
				for i < len(pat) && pat[i] != '\'' {
					i++
				}
				i++
				continue
			}
			j := i
			for j < len(pat) && pat[j] == pat[i] {
				j++
			}
			if strings.IndexByte(letters, pat[i]) >= 0 {
				n = j - i
			}
			i = j
		}
		return n
	}
	for i := 0; i+1 < len(p); i += 2 {
		var letters string
		switch p[i] {
		case "year":
			letters = "y"
		case "day":
			letters = "d"
		case "hour":
			letters = "hHKk"
		case "minute":
			letters = "m"
		case "second":
			letters = "s"
		case "month":
			letters = "ML"
		}
		if letters == "" {
			continue
		}
		n := runs(letters)
		v := "numeric"
		switch {
		case p[i] == "month" && n >= 3:
			v = map[int]string{3: "short", 4: "long", 5: "narrow"}[min(n, 5)]
		case n == 2:
			v = "2-digit"
		}
		extra = append(extra, "r."+p[i], v)
	}
	return append(p, extra...)
}

var (
	dfMu    sync.Mutex
	dfCache = map[string]*dateFormat{}
)

func dfOf(spec string) *dateFormat {
	dfMu.Lock()
	defer dfMu.Unlock()
	if v, ok := dfCache[spec]; ok {
		return v
	}
	p := decode(spec)
	z, _ := lookupZone(p.val("timeZone"))
	d := &dateFormat{loc: DataLocale(p.val("$key")), zone: z, req: p, hc: p.val("$hc")}
	d.res = Resolved{Key: p.val("$key"), Base: p.val("locale"), Tag: mustTag(p.val("$tag"))}
	d.pattern = d.build()
	if len(dfCache) >= 256 {
		clear(dfCache)
	}
	dfCache[spec] = d
	return d
}

// Pattern is the CLDR pattern a spec formats with.
func Pattern(spec string) string { return dfOf(spec).pattern }

func widen(pat string, letter byte, to int) string {
	return resize(pat, string(letter), to)
}

// resize rewrites every run of one of the letters to length n.
func resize(pat, letters string, n int) string {
	var sb strings.Builder
	for i := 0; i < len(pat); {
		c := pat[i]
		if c == '\'' {
			j := i + 1
			for j < len(pat) && !(pat[j] == '\'' && (j+1 >= len(pat) || pat[j+1] != '\'')) {
				if pat[j] == '\'' {
					j++
				}
				j++
			}
			if j < len(pat) {
				j++
			}
			sb.WriteString(pat[i:j])
			i = j
			continue
		}
		j := i
		for j < len(pat) && pat[j] == c {
			j++
		}
		if strings.IndexByte(letters, c) >= 0 {
			sb.WriteString(strings.Repeat(string(c), n))
		} else {
			sb.WriteString(pat[i:j])
		}
		i = j
	}
	return sb.String()
}

func (d *dateFormat) req1(k string) string { return d.req.val(k) }

// fixHour makes the hour letter that of the hour cycle.
func fixHour(pat, hc string) string {
	var letter string
	switch hc {
	case "h11":
		letter = "K"
	case "h12":
		letter = "h"
	case "h23":
		letter = "H"
	default:
		letter = "k"
	}
	return mapLetters(pat, "hHKk", letter)
}

func mapLetters(pat, from, to string) string {
	var sb strings.Builder
	q := false
	for i := 0; i < len(pat); i++ {
		c := pat[i]
		if c == '\'' {
			q = !q
		}
		if !q && strings.IndexByte(from, c) >= 0 {
			c = to[0]
		}
		sb.WriteByte(c)
	}
	return sb.String()
}

func twelve(hc string) bool { return hc == "h11" || hc == "h12" }

func (d *dateFormat) build() string {
	dt := &d.loc.Date
	ds, ts := d.req1("dateStyle"), d.req1("timeStyle")
	zoneLetters := func(style string) string {
		switch style {
		case "long", "longOffset", "longGeneric":
			return "zzzz"
		}
		return "z"
	}
	if ds != "" || ts != "" {
		var date, tm string
		if ds != "" {
			date = dt.DateStyle[ds]
		}
		if ts != "" {
			tm = dt.TimeStyle[ts]
			if twelve(d.hc) != (dt.Hc == "h12") {
				key := "Hms"
				if twelve(d.hc) {
					key = "hms"
				}
				if ts == "short" {
					key = key[:len(key)-1]
				}
				tm = dt.Time[key]
				if ts == "full" || ts == "long" {
					tm += " " + map[string]string{"full": "zzzz", "long": "z"}[ts]
				}
			}
			tm = fixHour(tm, d.hc)
		}
		switch {
		case date != "" && tm != "":
			return date + quoteLit(dt.GlueStyle[ds]) + tm
		case date != "":
			return date
		}
		return tm
	}
	// skeleton
	var dateKey, timeKey string
	mon := d.req1("month")
	if d.req1("weekday") != "" {
		dateKey += "E"
		if d.req1("weekday") == "long" {
			dateKey = "EEEE"
		}
	}
	if d.req1("year") != "" {
		dateKey += "y"
	}
	monClass := ""
	if mon != "" {
		monClass = map[string]string{"numeric": "M", "2-digit": "M", "short": "MMM", "long": "MMMM", "narrow": "MMMM"}[mon]
		dateKey += monClass
	}
	if d.req1("day") != "" {
		dateKey += "d"
	}
	eraKey := ""
	if d.req1("era") != "" && d.req1("year") != "" {
		if _, ok := dt.Date[dateKey+"G"]; ok {
			dateKey += "G"
			eraKey = "G"
		}
	}
	hour := d.req1("hour")
	if hour != "" {
		timeKey += map[bool]string{true: "h", false: "H"}[twelve(d.hc)]
	}
	if d.req1("minute") != "" {
		timeKey += "m"
	}
	if d.req1("second") != "" {
		timeKey += "s"
	}
	dp := d.req1("dayPeriod")
	if dp != "" && hour != "" && twelve(d.hc) {
		if _, ok := dt.Time["B"+timeKey]; ok { // the flexible day period replaces AM/PM
			timeKey = "B" + timeKey
		}
	}
	date := d.lookup(dt.Date, dateKey)
	zkey := ""
	if d.req1("timeZoneName") != "" && hour != "" {
		if _, ok := dt.Time[timeKey+"z"]; ok {
			zkey = "z"
		}
	}
	tm := d.lookup(dt.Time, timeKey+zkey)
	if (dateKey == "E" || dateKey == "EEEE") && timeKey != "" && zkey == "" {
		if p, ok := dt.Time["E"+timeKey]; ok { // CLDR has skeletons for a weekday with a time ("Ehm")
			tm, date = p, ""
			if d.req1("weekday") == "long" {
				tm = resize(tm, "Ec", 4)
			} else if d.req1("weekday") == "narrow" {
				tm = resize(tm, "Ec", 5)
			}
		}
	}
	// field widths
	if y := d.req1("year"); y == "2-digit" {
		date = resize(date, "y", 2)
	}
	if mon == "2-digit" {
		date = resize(date, "M", 2)
	}
	switch mon {
	case "short":
		date = resizeAlpha(date, 3)
	case "long":
		date = resizeAlpha(date, 4)
	case "narrow":
		date = resizeAlpha(date, 5)
	}
	if d.req1("day") == "2-digit" {
		date = resize(date, "d", 2)
	}
	if d.req1("weekday") == "narrow" && date != "" {
		date = resize(date, "Ec", 5)
	}
	if hour == "2-digit" {
		tm = resize(tm, "hHKk", 2)
	}
	if d.req1("minute") == "2-digit" {
		tm = resize(tm, "m", 2)
	}
	if d.req1("second") == "2-digit" {
		tm = resize(tm, "s", 2)
	}
	tm = fixHour(tm, d.hc)
	switch {
	case strings.HasPrefix(timeKey, "B"):
		tm = resize(tm, "B", map[string]int{"short": 1, "long": 4, "narrow": 5}[dp])
	case dp != "" && hour == "" && tm == "":
		tm = strings.Repeat("B", map[string]int{"short": 1, "long": 4, "narrow": 5}[dp])
	}
	if hour != "" && d.hc == "h24" {
		tm = mapLetters(tm, "H", "k")
	}
	if n := d.req1("fractionalSecondDigits"); n != "" {
		k, _ := strconv.Atoi(n)
		if i := strings.LastIndex(tm, "s"); i >= 0 {
			end := i + 1
			for end < len(tm) && tm[end] == 's' {
				end++
			}
			tm = tm[:end] + quoteLit(d.loc.Num.Dec) + strings.Repeat("S", k) + tm[end:]
		} else {
			tm = strings.TrimSpace(tm + " " + strings.Repeat("S", k))
		}
	}
	if e := d.req1("era"); e != "" {
		g := map[string]string{"short": "G", "long": "GGGG", "narrow": "GGGGG"}[e]
		if eraKey != "" {
			date = resize(date, "G", len(g))
		} else if dt.EraBefore {
			date = g + quoteLit(dt.EraSep) + date
		} else if date != "" {
			date += quoteLit(dt.EraSep) + g
		} else {
			date = g
		}
	}
	if z := d.req1("timeZoneName"); z != "" {
		l := zoneLetters(z)
		if zkey != "" {
			tm = resize(tm, "z", len(l))
		} else if tm != "" {
			tm += " " + l
		} else if date != "" {
			date += quoteLit(dt.Glue["short"]) + l
		} else {
			date = l
		}
	}
	if date != "" && tm != "" {
		g := "short"
		switch monClass {
		case "MMMM":
			g = "long"
			if d.req1("weekday") != "" {
				g = "full"
			}
		case "MMM":
			g = "medium"
		}
		return date + quoteLit(dt.Glue[g]) + tm
	}
	if date != "" {
		return date
	}
	return tm
}

func resizeAlpha(pat string, n int) string {
	// only the alphabetic month letters: runs of three or more
	var sb strings.Builder
	for i := 0; i < len(pat); {
		c := pat[i]
		if c == '\'' {
			j := i + 1
			for j < len(pat) && pat[j] != '\'' {
				j++
			}
			if j < len(pat) {
				j++
			}
			sb.WriteString(pat[i:j])
			i = j
			continue
		}
		j := i
		for j < len(pat) && pat[j] == c {
			j++
		}
		if (c == 'M' || c == 'L') && j-i >= 3 {
			sb.WriteString(strings.Repeat(string(c), n))
		} else {
			sb.WriteString(pat[i:j])
		}
		i = j
	}
	return sb.String()
}

// quoteLit writes literal text into a pattern.
func quoteLit(s string) string {
	if s == "" {
		return ""
	}
	var sb strings.Builder
	q := false
	for _, r := range s {
		letter := r < 128 && (r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z')
		if r == '\'' {
			sb.WriteString("''")
			continue
		}
		if letter != q {
			sb.WriteByte('\'')
			q = letter
		}
		sb.WriteRune(r)
	}
	if q {
		sb.WriteByte('\'')
	}
	return sb.String()
}

// lookup finds the pattern of a skeleton key; when the table lacks it, the
// fields are formatted one by one.
func (d *dateFormat) lookup(table map[string]string, key string) string {
	if key == "" {
		return ""
	}
	if p, ok := table[key]; ok {
		return p
	}
	if strings.HasPrefix(key, "EEEE") { // the table lacks the long weekday: widen the short one
		if p, ok := table["E"+key[4:]]; ok {
			return resize(p, "Ec", 4)
		}
	}
	var parts []string
	for _, k := range splitKey(strings.TrimSuffix(strings.TrimSuffix(key, "z"), "G")) {
		if p, ok := table[k]; ok {
			parts = append(parts, p)
		}
	}
	return strings.Join(parts, " ")
}

// splitKey cuts a skeleton key into its single-field keys.
func splitKey(key string) []string {
	var out []string
	for i := 0; i < len(key); {
		j := i + 1
		if key[i] == 'E' && strings.HasPrefix(key[i:], "EEEE") {
			j = i + 4
		}
		if key[i] == 'M' {
			for j < len(key) && key[j] == 'M' {
				j++
			}
		}
		out = append(out, key[i:j])
		i = j
	}
	return out
}

// DateFormat formats the time value ms (milliseconds since the epoch).
func DateFormat(spec string, ms float64, parts bool) ([]string, error) {
	d := dfOf(spec)
	if math.IsNaN(ms) || math.Abs(ms) > 8.64e15 {
		return nil, rangeErr("Invalid time value")
	}
	return flat(d.format(ms), parts), nil
}

// DateFormatRange formats a range of two times.
func DateFormatRange(spec string, a, b float64) ([]string, error) {
	d := dfOf(spec)
	for _, x := range []float64{a, b} {
		if math.IsNaN(x) || math.Abs(x) > 8.64e15 {
			return nil, rangeErr("Invalid time value")
		}
	}
	x, y := flat(d.format(a), false)[0], flat(d.format(b), false)[0]
	if x == y {
		return []string{x}, nil
	}
	return []string{x + d.loc.Date.Range + y}, nil
}

func pad(n, width int) string {
	s := strconv.Itoa(n)
	for len(s) < width {
		s = "0" + s
	}
	return s
}

func (d *dateFormat) format(ms float64) []Part {
	dt := &d.loc.Date
	t := time.UnixMilli(int64(ms)).In(d.zone.loc)
	var out []Part
	lit := func(s string) {
		if s == "" {
			return
		}
		if n := len(out); n > 0 && out[n-1].Type == "literal" {
			out[n-1].Value += s
			return
		}
		out = append(out, Part{"literal", s})
	}
	p := d.pattern
	for i := 0; i < len(p); {
		c := p[i]
		if c == '\'' {
			if i+1 < len(p) && p[i+1] == '\'' {
				lit("'")
				i += 2
				continue
			}
			j := i + 1
			var sb strings.Builder
			for j < len(p) {
				if p[j] == '\'' {
					if j+1 < len(p) && p[j+1] == '\'' {
						sb.WriteByte('\'')
						j += 2
						continue
					}
					break
				}
				sb.WriteByte(p[j])
				j++
			}
			lit(sb.String())
			i = j + 1
			continue
		}
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z') {
			_, w := utf8.DecodeRuneInString(p[i:])
			lit(p[i : i+w])
			i += w
			continue
		}
		j := i
		for j < len(p) && p[j] == c {
			j++
		}
		n := j - i
		i = j
		var typ, val string
		switch c {
		case 'y':
			typ = "year"
			y := t.Year()
			if y <= 0 {
				y = 1 - y
			}
			if n == 2 {
				val = pad(y%100, 2)
			} else {
				val = pad(y, n)
			}
		case 'M', 'L':
			typ = "month"
			m := int(t.Month()) - 1
			switch {
			case n <= 2:
				val = pad(m+1, n)
			default:
				style := map[int]string{3: "short", 4: "long", 5: "narrow"}[min(n, 5)]
				names := dt.Months[style]
				if c == 'L' {
					names = dt.MonthsS[style]
				}
				val = names[m]
			}
		case 'd':
			typ, val = "day", pad(t.Day(), n)
		case 'E', 'c':
			typ = "weekday"
			style := "short"
			if n == 4 {
				style = "long"
			} else if n >= 5 {
				style = "narrow"
			}
			names := dt.Days
			if c == 'c' {
				names = dt.DaysS
			}
			val = names[style][int(t.Weekday())]
		case 'G':
			typ = "era"
			style := "short"
			if n == 4 {
				style = "long"
			} else if n >= 5 {
				style = "narrow"
			}
			idx := 0
			if t.Year() <= 0 {
				idx = 1
			}
			val = dt.Eras[style][idx]
		case 'a':
			typ, val = "dayPeriod", dt.Am
			if t.Hour() >= 12 {
				val = dt.Pm
			}
		case 'B':
			typ, val = "dayPeriod", d.dayPeriod(t, n)
		case 'h', 'H', 'K', 'k':
			typ = "hour"
			h := t.Hour()
			switch c {
			case 'h':
				h %= 12
				if h == 0 {
					h = 12
				}
			case 'K':
				h %= 12
			case 'k':
				if h == 0 {
					h = 24
				}
			}
			val = pad(h, n)
		case 'm':
			typ, val = "minute", pad(t.Minute(), n)
		case 's':
			typ, val = "second", pad(t.Second(), n)
		case 'S':
			typ = "fractionalSecond"
			val = pad(t.Nanosecond()/1e6, 3)[:min(n, 3)]
		case 'z':
			typ, val = "timeZoneName", d.zoneName(t, n == 4)
		default:
			lit(string(c))
			continue
		}
		out = append(out, Part{typ, val})
	}
	return out
}

// zoneName is the name of the zone at t in the style asked: the CLDR name when the locale has one,
// else a GMT offset.
func (d *dateFormat) zoneName(t time.Time, long bool) string {
	g := d.loc.Date.Gmt
	style := d.req1("timeZoneName")
	if style == "" {
		style = map[bool]string{true: "long", false: "short"}[long]
	}
	if d.zone.utc && (style == "short" || style == "long" || strings.HasSuffix(style, "Generic")) {
		if long {
			return d.loc.Date.UTC[1]
		}
		return d.loc.Date.UTC[0]
	}
	_, off := t.Zone()
	if i := map[string]int{"long": 0, "short": 2, "longGeneric": 4, "shortGeneric": 6}[style]; style != "shortOffset" && style != "longOffset" {
		if n := zoneName(d.res.Key, d.zone.name, i, off); n != "" {
			return n
		}
	}
	prefix := g["pos"][:strings.IndexAny(g["pos"], "+-")]
	if off == 0 {
		if long || style == "longOffset" {
			return prefix + "+00:00"
		}
		return prefix + "+0"
	}
	neg := off < 0
	if neg {
		off = -off
	}
	sign := "+"
	if neg {
		_, w := utf8.DecodeRuneInString(g["neg"][len(prefix):])
		sign = g["neg"][len(prefix) : len(prefix)+w]
	}
	h, m := off/3600, off%3600/60
	if long || style == "longOffset" {
		return prefix + sign + pad(h, 2) + ":" + pad(m, 2)
	}
	if m == 0 {
		return prefix + sign + strconv.Itoa(h)
	}
	return prefix + sign + strconv.Itoa(h) + ":" + pad(m, 2)
}

// dayPeriod is the flexible day period (pattern letter B, n letters wide) of the time of day t:
// the time is cut to the fields the pattern shows, so that "noon" and "midnight" (the periods of
// one exact time) apply to 12 o'clock and to 12:00 but not to 12:00:01 when seconds are shown.
func (d *dateFormat) dayPeriod(t time.Time, n int) string {
	w := map[int]string{1: "short", 4: "long", 5: "narrow"}[n]
	dp, ok := d.loc.Date.DayPeriod[w]
	if !ok {
		return ""
	}
	min, sec := t.Hour()*60+t.Minute(), t.Second()
	if d.req1("second") == "" {
		sec = 0
	}
	if d.req1("minute") == "" && d.req1("second") == "" {
		min = t.Hour() * 60
	}
	if sec == 0 {
		if v, ok := dp.Fixed[strconv.Itoa(min)]; ok {
			return v
		}
	}
	name := ""
	for _, r := range dp.Runs {
		if r.T > min {
			break
		}
		name = r.N
	}
	return name
}
