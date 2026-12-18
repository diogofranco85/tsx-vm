package vm

import (
	"math"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/diogofranco85/tsx-vm/vm/intl"
)

// maxStringUnits bounds a string built by repeat or pad, like V8's limit, so
// a runaway count traps instead of exhausting host memory.
const maxStringUnits = 1<<29 - 24

var errStringLength = rangeError("invalid string length")

// ustr indexes a string by UTF-16 code unit. ASCII strings use their bytes
// directly (O(1)); any other string is transcoded once, O(n).
//
// ponytail: a Go string cannot hold a lone surrogate, so slicing through the
// middle of an astral character ("😀".slice(0, 1)) yields U+FFFD where JS
// yields "\uD83D". Lengths and indices stay exact; only that half-character
// text differs. Fixing it means storing non-ASCII strings as []uint16.
type ustr struct {
	s     string
	units []uint16 // nil when s is ASCII
}

func newUstr(s string) ustr {
	if isASCII(s) {
		return ustr{s: s}
	}
	return ustr{s: s, units: utf16.Encode([]rune(s))}
}

// ustrOf indexes the string value v, caching the ASCII flag or the UTF-16
// units on its box so that a loop of charCodeAt/[i] is O(1) per call.
func ustrOf(v Value) ustr {
	want(v, KindString)
	b := (*strBox)(v.p)
	if b.s == "" {
		return ustr{} // the shared empty box must not be written
	}
	if b.state == 0 {
		if isASCII(b.s) {
			b.state = 1
		} else {
			b.units, b.state = utf16.Encode([]rune(b.s)), 2
		}
	}
	return ustr{s: b.s, units: b.units}
}

func (u ustr) len() int {
	if u.units == nil {
		return len(u.s)
	}
	return len(u.units)
}

func (u ustr) unit(i int) uint16 {
	if u.units == nil {
		return uint16(u.s[i])
	}
	return u.units[i]
}

// sub returns the code units [from, to) as a string.
func (u ustr) sub(from, to int) string {
	if u.units == nil {
		return u.s[from:to]
	}
	return string(utf16.Decode(u.units[from:to]))
}

// index finds search at or after unit from, returning a unit index or -1.
func (u ustr) index(search string, from int) int {
	if u.units == nil && isASCII(search) {
		if i := strings.Index(u.s[from:], search); i >= 0 {
			return i + from
		}
		return -1
	}
	return unitsIndex(u.allUnits(), newUstr(search).allUnits(), from)
}

// lastIndex finds the last occurrence of search, or -1.
func (u ustr) lastIndex(search string) int {
	if u.units == nil && isASCII(search) {
		return strings.LastIndex(u.s, search)
	}
	hay, needle := u.allUnits(), newUstr(search).allUnits()
	for i := len(hay) - len(needle); i >= 0; i-- {
		if unitsEqual(hay[i:i+len(needle)], needle) {
			return i
		}
	}
	return -1
}

func (u ustr) allUnits() []uint16 {
	if u.units != nil {
		return u.units
	}
	out := make([]uint16, len(u.s))
	for i := 0; i < len(u.s); i++ {
		out[i] = uint16(u.s[i])
	}
	return out
}

func unitsIndex(hay, needle []uint16, from int) int {
	for i := from; i+len(needle) <= len(hay); i++ {
		if unitsEqual(hay[i:i+len(needle)], needle) {
			return i
		}
	}
	return -1
}

func unitsEqual(a, b []uint16) bool {
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

var stringNatives = map[string]NativeFunc{
	"String.length":      strFn(func(u ustr, _ []Value) (Value, error) { return Num(float64(u.len())), nil }),
	"String.index":       strFn(strIndex),
	"String.at":          strFn(strAt),
	"String.charAt":      strFn(strCharAt),
	"String.charCodeAt":  strFn(strCharCodeAt),
	"String.codePointAt": strFn(strCodePointAt),
	"String.indexOf":     strFn(strIndexOf),
	"String.lastIndexOf": strFn(strLastIndexOf),
	"String.includes": strFn(func(u ustr, a []Value) (Value, error) {
		return Bool(u.index(asStr(a[0]), clampIndex(optNum(a, 1, 0), u.len())) >= 0), nil
	}),
	"String.startsWith": strFn(func(u ustr, a []Value) (Value, error) {
		return Bool(u.matchesAt(asStr(a[0]), clampIndex(optNum(a, 1, 0), u.len()))), nil
	}),
	"String.endsWith": strFn(func(u ustr, a []Value) (Value, error) {
		end := clampIndex(optNum(a, 1, math.Inf(1)), u.len())
		return Bool(u.matchesAt(asStr(a[0]), end-newUstr(asStr(a[0])).len())), nil
	}),
	"String.slice":     strFn(strSlice),
	"String.substring": strFn(strSubstring),
	// ponytail: Go's simple case mapping; JS's special casing ("ß" to "SS",
	// final sigma) differs. Add a SpecialCase table when a program needs it.
	"String.toUpperCase": rawStrFn(func(s string, _ []Value) Value { return Str(strings.ToUpper(s)) }),
	"String.toLowerCase": rawStrFn(func(s string, _ []Value) Value { return Str(strings.ToLower(s)) }),
	"String.normalize": func(_ *Machine, a []Value) (Value, error) {
		form := "NFC"
		if len(a) > 1 {
			form = asStr(a[1])
		}
		out, err := intl.Normalize(asStr(a[0]), form)
		return Str(out), intlErr(err)
	},
	"String.trim":       rawStrFn(func(s string, _ []Value) Value { return Str(strings.TrimFunc(s, isJSSpace)) }),
	"String.trimStart":  rawStrFn(func(s string, _ []Value) Value { return Str(strings.TrimLeftFunc(s, isJSSpace)) }),
	"String.trimEnd":    rawStrFn(func(s string, _ []Value) Value { return Str(strings.TrimRightFunc(s, isJSSpace)) }),
	"String.repeat":     func(m *Machine, a []Value) (Value, error) { return strRepeat(m, newUstr(asStr(a[0])), a[1:]) },
	"String.padStart":   func(m *Machine, a []Value) (Value, error) { return strPad(m, newUstr(asStr(a[0])), a[1:], true) },
	"String.padEnd":     func(m *Machine, a []Value) (Value, error) { return strPad(m, newUstr(asStr(a[0])), a[1:], false) },
	"String.split":      func(m *Machine, a []Value) (Value, error) { return strSplit(m, ustrOf(a[0]), a[1:]) },
	"String.codePoints": strCodePoints,
	"String.replace":    func(m *Machine, a []Value) (Value, error) { return strReplace(m, a, false) },
	"String.replaceAll": func(m *Machine, a []Value) (Value, error) { return strReplace(m, a, true) },
}

// strFn adapts a method that needs UTF-16 indexing of its receiver.
func strFn(f func(u ustr, rest []Value) (Value, error)) NativeFunc {
	return func(_ *Machine, args []Value) (Value, error) {
		return f(ustrOf(args[0]), args[1:])
	}
}

// rawStrFn adapts a method whose result does not depend on code unit
// positions, so it can work on the UTF-8 bytes directly.
func rawStrFn(f func(s string, rest []Value) Value) NativeFunc {
	return func(_ *Machine, args []Value) (Value, error) {
		return f(asStr(args[0]), args[1:]), nil
	}
}

func strIndex(u ustr, a []Value) (Value, error) {
	i, err := checkIndex(asNum(a[0]), u.len(), "a string")
	if err != nil {
		return Null, err
	}
	return Str(u.sub(i, i+1)), nil
}

func strAt(u ustr, a []Value) (Value, error) {
	i := toInteger(asNum(a[0]))
	if i < 0 {
		i += float64(u.len())
	}
	if i < 0 || i >= float64(u.len()) {
		return Null, nil
	}
	return Str(u.sub(int(i), int(i)+1)), nil
}

func strCharAt(u ustr, a []Value) (Value, error) {
	i := toInteger(optNum(a, 0, 0))
	if i < 0 || i >= float64(u.len()) {
		return Str(""), nil
	}
	return Str(u.sub(int(i), int(i)+1)), nil
}

func strCharCodeAt(u ustr, a []Value) (Value, error) {
	i := toInteger(optNum(a, 0, 0))
	if i < 0 || i >= float64(u.len()) {
		return Num(math.NaN()), nil
	}
	return Num(float64(u.unit(int(i)))), nil
}

func strCodePointAt(u ustr, a []Value) (Value, error) {
	i := toInteger(optNum(a, 0, 0))
	if i < 0 || i >= float64(u.len()) {
		return Null, nil
	}
	k := int(i)
	first := rune(u.unit(k))
	if utf16.IsSurrogate(first) && k+1 < u.len() {
		if r := utf16.DecodeRune(first, rune(u.unit(k+1))); r != 0xfffd {
			return Num(float64(r)), nil
		}
	}
	return Num(float64(first)), nil
}

// matchesAt reports that search occurs exactly at unit position at.
func (u ustr) matchesAt(search string, at int) bool {
	if u.units == nil && isASCII(search) {
		return at >= 0 && at+len(search) <= len(u.s) && u.s[at:at+len(search)] == search
	}
	needle := newUstr(search).allUnits()
	hay := u.allUnits()
	return at >= 0 && at+len(needle) <= len(hay) && unitsEqual(hay[at:at+len(needle)], needle)
}

// strLastIndexOf is JS lastIndexOf(search, from?): the last occurrence that
// starts at or before from (NaN or omitted means the end).
func strLastIndexOf(u ustr, a []Value) (Value, error) {
	from := math.Inf(1)
	if len(a) > 1 && !math.IsNaN(asNum(a[1])) {
		from = asNum(a[1])
	}
	start := clampIndex(from, u.len())
	n := newUstr(asStr(a[0])).len()
	for i := min(start, u.len()-n); i >= 0; i-- {
		if u.matchesAt(asStr(a[0]), i) {
			return Num(float64(i)), nil
		}
	}
	return Num(-1), nil
}

func strIndexOf(u ustr, a []Value) (Value, error) {
	from := clampIndex(optNum(a, 1, 0), u.len())
	return Num(float64(u.index(asStr(a[0]), from))), nil
}

func strSlice(u ustr, a []Value) (Value, error) {
	n := u.len()
	from := relativeIndex(asNum(a[0]), n)
	to := relativeIndex(optNum(a, 1, math.Inf(1)), n)
	if from >= to {
		return Str(""), nil
	}
	return Str(u.sub(from, to)), nil
}

func strSubstring(u ustr, a []Value) (Value, error) {
	n := u.len()
	from := clampIndex(asNum(a[0]), n)
	to := clampIndex(optNum(a, 1, math.Inf(1)), n)
	if from > to {
		from, to = to, from
	}
	return Str(u.sub(from, to)), nil
}

func strRepeat(m *Machine, u ustr, a []Value) (Value, error) {
	raw := asNum(a[0])
	count := toInteger(raw)
	if count < 0 || math.IsInf(count, 0) {
		return Null, rangeError("invalid count value: %s", FormatNumber(raw))
	}
	if len(u.s) == 0 || count == 0 {
		return Str(""), nil
	}
	if float64(u.len())*count > maxStringUnits {
		return Null, errStringLength
	}
	if err := m.fitsErr(len(u.s) * int(count)); err != nil {
		return Null, err
	}
	return Str(strings.Repeat(u.s, int(count))), nil
}

func strPad(m *Machine, u ustr, a []Value, atStart bool) (Value, error) {
	target := toInteger(asNum(a[0]))
	fill := " "
	if len(a) > 1 {
		fill = asStr(a[1])
	}
	n := u.len()
	if target <= float64(n) || fill == "" {
		return Str(u.s), nil
	}
	if target > maxStringUnits {
		return Null, errStringLength
	}
	f := newUstr(fill)
	need := int(target) - n
	if err := m.fitsErr(len(fill) * (need/f.len() + 1)); err != nil {
		return Null, err
	}
	pad := strings.Repeat(fill, need/f.len()) + f.sub(0, need%f.len())
	if atStart {
		return Str(pad + u.s), nil
	}
	return Str(u.s + pad), nil
}

// strCodePoints is what for...of walks: one string per code point, so an
// astral character stays whole (split("") would cut it into two halves).
func strCodePoints(m *Machine, a []Value) (Value, error) {
	s := asStr(a[0])
	if err := m.fitsErr(len(s) * perElemCost); err != nil {
		return Null, err
	}
	elems := make([]Value, 0, len(s))
	for _, r := range s {
		elems = append(elems, Str(string(r)))
	}
	return Ref(&Array{Elems: elems}), nil
}

// perElemCost is what one string element of a split or a code point walk
// costs the host (Value, string header, a Go string), for the memory check
// made before the array is built.
const perElemCost = 64

func strSplit(m *Machine, u ustr, a []Value) (Value, error) {
	if len(a) == 0 {
		return Ref(&Array{Elems: []Value{Str(u.s)}}), nil
	}
	sep := asStr(a[0])
	var parts []string
	n := u.len()
	if sep != "" {
		n = strings.Count(u.s, sep) + 1
	}
	if err := m.fitsErr(n*perElemCost + len(u.s)); err != nil {
		return Null, err
	}
	if sep == "" {
		parts = make([]string, u.len())
		for i := range parts {
			parts[i] = u.sub(i, i+1)
		}
	} else {
		parts = strings.Split(u.s, sep)
	}
	elems := make([]Value, len(parts))
	for i, p := range parts {
		elems[i] = Str(p)
	}
	return Ref(&Array{Elems: elems}), nil
}

// strReplace checks the size of the result before building it: a 30000 byte
// string with 30000 matches of a 30000 byte replacement would be 900 MB.
func strReplace(m *Machine, a []Value, all bool) (Value, error) {
	s, pattern, repl := asStr(a[0]), asStr(a[1]), asStr(a[2])
	if n := replaceSizeBound(s, pattern, repl, all); n > maxStringUnits {
		return Null, errStringLength
	} else if err := m.fitsErr(n); err != nil {
		return Null, err
	}
	return Str(replace(s, pattern, repl, all)), nil
}

// replaceSizeBound is an upper bound, in bytes, of what replace builds.
func replaceSizeBound(s, pattern, repl string, all bool) int {
	matches := 1
	if all {
		if pattern == "" {
			matches = utf8.RuneCountInString(s) + 1
		} else {
			matches = strings.Count(s, pattern)
		}
	}
	per := len(repl)
	for i := 0; i+1 < len(repl); i++ {
		if repl[i] != '$' {
			continue
		}
		switch repl[i+1] {
		case '`', '\'':
			per += len(s)
		case '&':
			per += len(pattern)
		}
		i++
	}
	if matches > 0 && per > (math.MaxInt/2-len(s))/matches {
		return math.MaxInt / 2
	}
	return len(s) + matches*per
}

// replace implements String.prototype.replace and replaceAll with a string
// pattern. An empty pattern matches before every character and at the end.
//
// ponytail: an empty pattern advances by code point, not by UTF-16 unit, so
// replaceAll("", x) does not split astral characters the way JS does.
func replace(s, pattern, replacement string, all bool) string {
	var sb strings.Builder
	last, at := 0, 0
	for at <= len(s) {
		i := strings.Index(s[at:], pattern)
		if i < 0 {
			break
		}
		i += at
		end := i + len(pattern)
		sb.WriteString(s[last:i])
		expand(&sb, replacement, s, i, end)
		last = end
		if !all {
			break
		}
		at = end
		if pattern == "" {
			_, size := utf8.DecodeRuneInString(s[at:])
			if size == 0 {
				break
			}
			at += size
		}
	}
	sb.WriteString(s[last:])
	return sb.String()
}

// expand appends a replacement template with JS's $ substitutions for a match
// of s[from:to]: $$, $&, $` and $'. A string pattern has no capture groups, so
// $1 and $<name> stay literal, as in JavaScript.
func expand(sb *strings.Builder, tmpl, s string, from, to int) {
	for i := 0; i < len(tmpl); i++ {
		if tmpl[i] != '$' || i+1 == len(tmpl) {
			sb.WriteByte(tmpl[i])
			continue
		}
		switch tmpl[i+1] {
		case '$':
			sb.WriteByte('$')
		case '&':
			sb.WriteString(s[from:to])
		case '`':
			sb.WriteString(s[:from])
		case '\'':
			sb.WriteString(s[to:])
		default:
			sb.WriteByte('$')
			continue
		}
		i++
	}
}
