package compiler

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// npm-style semver ranges, for peerDependencies. A range is `||`-separated
// sets; a set is space-separated comparators (AND), `A - B`, `~`, `^`, x-ranges
// and `*`. A pre-release version satisfies a set only when one comparator of
// that set carries a pre-release on the same major.minor.patch (as npm does).

type semComp struct {
	op     string // "<", "<=", ">", ">=", "="
	v      [3]int
	pre    string // "-rc.1" or ""
	hasPre bool
}

// SemRange is a parsed range: OR of AND-sets.
type SemRange struct {
	src  string
	sets [][]semComp
}

func (r *SemRange) String() string { return r.src }

var (
	opSpaceRe = regexp.MustCompile(`(~>|~|\^|<=|>=|<|>|=)\s+`)
	hyphenRe  = regexp.MustCompile(`^(\S+)\s+-\s+(\S+)$`)
	partialRe = regexp.MustCompile(`^[v=]*([0-9]+|[xX*])(?:\.([0-9]+|[xX*])(?:\.([0-9]+|[xX*])(-[0-9A-Za-z.-]+)?(?:\+[0-9A-Za-z.-]+)?)?)?$`)
)

// ParseSemRange parses an npm-style range.
func ParseSemRange(s string) (*SemRange, error) {
	r := &SemRange{src: s}
	for _, part := range strings.Split(s, "||") {
		part = strings.TrimSpace(part)
		set, err := parseSemSet(opSpaceRe.ReplaceAllString(part, "$1"))
		if err != nil {
			return nil, fmt.Errorf("invalid version range %q: %v", s, err)
		}
		r.sets = append(r.sets, set)
	}
	return r, nil
}

type partial struct {
	n    [3]int
	have int // how many of major, minor, patch are numbers
	pre  string
}

func parsePartial(s string) (partial, error) {
	m := partialRe.FindStringSubmatch(s)
	if m == nil {
		return partial{}, fmt.Errorf("%q is not a version", s)
	}
	p := partial{pre: m[4]}
	for i := 0; i < 3; i++ {
		if m[i+1] == "" || strings.ContainsAny(m[i+1], "xX*") {
			break
		}
		p.n[i], _ = strconv.Atoi(m[i+1])
		p.have = i + 1
	}
	if p.have < 3 && p.pre != "" {
		return partial{}, fmt.Errorf("%q: a pre-release needs major.minor.patch", s)
	}
	return p, nil
}

func (p partial) low() semComp {
	return semComp{op: ">=", v: p.n, pre: p.pre, hasPre: p.pre != ""}
}

// next is the exclusive upper bound that bumps component idx.
func (p partial) next(idx int) semComp {
	v := p.n
	v[idx]++
	for i := idx + 1; i < 3; i++ {
		v[i] = 0
	}
	return semComp{op: "<", v: v}
}

func parseSemSet(s string) ([]semComp, error) {
	if s == "" {
		return []semComp{{op: ">=", v: [3]int{}}}, nil
	}
	if m := hyphenRe.FindStringSubmatch(s); m != nil {
		a, err := parsePartial(m[1])
		if err != nil {
			return nil, err
		}
		b, err := parsePartial(m[2])
		if err != nil {
			return nil, err
		}
		out := []semComp{a.low()}
		if b.have == 3 {
			out = append(out, semComp{op: "<=", v: b.n, pre: b.pre, hasPre: b.pre != ""})
		} else if b.have > 0 {
			out = append(out, b.next(b.have-1))
		}
		return out, nil
	}
	var out []semComp
	for _, tok := range strings.Fields(s) {
		cs, err := parseSemToken(tok)
		if err != nil {
			return nil, err
		}
		out = append(out, cs...)
	}
	return out, nil
}

func parseSemToken(tok string) ([]semComp, error) {
	op := ""
	for _, o := range []string{"~>", "~", "^", "<=", ">=", "<", ">", "="} {
		if strings.HasPrefix(tok, o) {
			op, tok = o, tok[len(o):]
			break
		}
	}
	p, err := parsePartial(tok)
	if err != nil {
		return nil, err
	}
	exact := semComp{op: "=", v: p.n, pre: p.pre, hasPre: p.pre != ""}
	switch op {
	case "", "=":
		switch p.have {
		case 0:
			return []semComp{{op: ">=", v: [3]int{}}}, nil
		case 3:
			return []semComp{exact}, nil
		}
		return []semComp{p.low(), p.next(p.have - 1)}, nil
	case "~", "~>":
		if p.have == 0 {
			return []semComp{{op: ">=", v: [3]int{}}}, nil
		}
		idx := 0
		if p.have > 1 {
			idx = 1
		}
		return []semComp{p.low(), p.next(idx)}, nil
	case "^":
		if p.have == 0 {
			return []semComp{{op: ">=", v: [3]int{}}}, nil
		}
		idx := 2 // the first non-zero component, or the last given
		for i := 0; i < 3; i++ {
			if p.n[i] != 0 || i >= p.have-1 {
				idx = i
				break
			}
		}
		return []semComp{p.low(), p.next(idx)}, nil
	case ">":
		if p.have == 0 {
			return []semComp{{op: "<", v: [3]int{}}}, nil // nothing is > *
		}
		if p.have == 3 {
			return []semComp{{op: ">", v: p.n, pre: p.pre, hasPre: p.pre != ""}}, nil
		}
		n := p.next(p.have - 1)
		return []semComp{{op: ">=", v: n.v}}, nil
	case "<=":
		if p.have == 0 {
			return []semComp{{op: ">=", v: [3]int{}}}, nil
		}
		if p.have == 3 {
			return []semComp{{op: "<=", v: p.n, pre: p.pre, hasPre: p.pre != ""}}, nil
		}
		return []semComp{p.next(p.have - 1)}, nil
	case ">=":
		return []semComp{p.low()}, nil
	default: // "<"
		if p.have == 0 {
			return []semComp{{op: "<", v: [3]int{}}}, nil
		}
		return []semComp{{op: "<", v: p.n, pre: p.pre, hasPre: p.pre != ""}}, nil
	}
}

func (c semComp) version() string {
	return fmt.Sprintf("v%d.%d.%d%s", c.v[0], c.v[1], c.v[2], c.pre)
}

func (c semComp) test(ver string) bool {
	d := cmpVersion(ver, c.version())
	switch c.op {
	case "<":
		return d < 0
	case "<=":
		return d <= 0
	case ">":
		return d > 0
	case ">=":
		return d >= 0
	}
	return d == 0
}

// Satisfies reports whether ver (a v1.2.3 tag) is in the range. A commit hash
// is never in a range.
func (r *SemRange) Satisfies(ver string) bool {
	m := semverRe.FindStringSubmatch(ver)
	if m == nil {
		return false
	}
	var t [3]int
	for i := range t {
		t[i], _ = strconv.Atoi(m[i+1])
	}
	for _, set := range r.sets {
		ok := true
		for _, c := range set {
			ok = ok && c.test(ver)
		}
		if ok && m[4] != "" {
			ok = false // a pre-release needs a comparator on the same tuple
			for _, c := range set {
				ok = ok || c.hasPre && c.v == t
			}
		}
		if ok {
			return true
		}
	}
	return false
}
