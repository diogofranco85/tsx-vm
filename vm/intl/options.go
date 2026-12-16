package intl

import (
	"strconv"
	"strings"
)

// A spec is a resolved set of options encoded as one string, so the natives
// stay stateless: the TSX-VM class keeps the spec and hands it back on every
// call, and the decoded formatter is cached by it.
const sep = "\x1f"

type pairs []string // k, v, k, v...

func (p pairs) get(k string) (string, bool) {
	for i := 0; i+1 < len(p); i += 2 {
		if p[i] == k {
			return p[i+1], true
		}
	}
	return "", false
}

func (p pairs) val(k string) string { v, _ := p.get(k); return v }

func (p *pairs) set(k, v string) { *p = append(*p, k, v) }

func encode(p pairs) string { return strings.Join(p, sep) }

func decode(spec string) pairs {
	if spec == "" {
		return nil
	}
	return strings.Split(spec, sep)
}

// Options returns the resolved options of a spec as k, v, k, v...
func Options(spec string) []string {
	p := decode(spec)
	// "r.k" holds the value resolvedOptions() reports for k when it differs
	// from the one asked for
	resolved := map[string]string{}
	for i := 0; i+1 < len(p); i += 2 {
		if strings.HasPrefix(p[i], "r.") {
			resolved[p[i][2:]] = p[i+1]
		}
	}
	if len(resolved) > 0 {
		var out pairs
		for i := 0; i+1 < len(p); i += 2 {
			switch {
			case strings.HasPrefix(p[i], "r."):
			case resolved[p[i]] != "":
				out.set(p[i], resolved[p[i]])
			default:
				out.set(p[i], p[i+1])
			}
		}
		return out
	}
	if _, ok := p.get("compactRounding"); ok { // compact notation rounds to 2 significant digits or an integer
		var out pairs
		for i := 0; i+1 < len(p); i += 2 {
			if p[i] != "compactRounding" {
				out = append(out, p[i], p[i+1])
			}
		}
		out.set("minimumFractionDigits", "0")
		out.set("maximumFractionDigits", "0")
		out.set("minimumSignificantDigits", "1")
		out.set("maximumSignificantDigits", "2")
		return out
	}
	return p
}

// input reads the options a program passed (k, v, k, v...) the way
// ECMA-402's GetOption does.
type input struct {
	p    pairs
	ctor string // "NumberFormat", for the error messages
}

func (in input) has(k string) bool { _, ok := in.p.get(k); return ok }

// str reads a string option that must be one of allowed (any when allowed is
// nil), or def when absent.
func (in input) str(k string, allowed []string, def string) (string, error) {
	v, ok := in.p.get(k)
	if !ok {
		return def, nil
	}
	if allowed != nil {
		for _, a := range allowed {
			if a == v {
				return v, nil
			}
		}
		return "", rangeErr("Value %s out of range for Intl.%s options property %s", v, in.ctor, k)
	}
	return v, nil
}

// boolean reads "true"/"false".
func (in input) boolean(k string) (val, ok bool) {
	v, has := in.p.get(k)
	return v == "true", has
}

// num reads an integer option in [lo, hi].
func (in input) num(k string, lo, hi int) (int, bool, error) {
	v, ok := in.p.get(k)
	if !ok {
		return 0, false, nil
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil || f != f || f < float64(lo) || f > float64(hi) {
		return 0, false, rangeErr("%s value is out of range.", k)
	}
	return int(f), true, nil // floor, as ToIntegerOrInfinity truncates
}

// nest stores a spec inside another one; unnest undoes it.
func nest(spec string) string   { return strings.ReplaceAll(spec, sep, "\x1e") }
func unnest(spec string) string { return strings.ReplaceAll(spec, "\x1e", sep) }
