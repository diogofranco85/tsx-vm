package compiler

import (
	"fmt"
	"sort"
	"strings"
)

// UnfixableError says why `tsv fix` left a file alone.
type UnfixableError struct{ File, Msg string }

func (e *UnfixableError) Error() string { return e.File + ": " + e.Msg }

type fixEdit struct {
	at, del int
	add     string
}

// Fix rewrites source to the current language (spec/fix.md). Standard-module
// specifiers become the canonical `tsv:` form: "node:x" always, and a bare "x"
// too when bare is set. `import * as x from "tsv:..."` becomes `import x from`;
// `import * as ns from "./m"` lists the members used; `export * from "./y"`
// lists the names of y, which names(spec) returns (nil: not resolvable). Only
// the touched text changes. It returns the new text and the number of edits;
// a file that cannot be rewritten safely gives an *UnfixableError.
func Fix(source, file string, bare bool, names func(spec string) ([]string, error)) (string, int, error) {
	f, err := Parse(source, file)
	if err != nil {
		return "", 0, err
	}
	toks, err := Tokenize(source, file)
	if err != nil {
		return "", 0, err
	}
	starts := []int{0}
	for i := 0; i < len(source); i++ {
		if source[i] == '\n' {
			starts = append(starts, i+1)
		}
	}
	at := func(t Token) int { return starts[t.Line-1] + t.Col - 1 }
	var edits []fixEdit
	seen := map[int]bool{}
	for _, d := range f.Imports {
		p := d.Ref.Pos
		if p.Line < 1 || p.Line > len(starts) {
			continue
		}
		q := starts[p.Line-1] + p.Col - 1 // the opening quote
		if q >= len(source) || seen[q] || (source[q] != '"' && source[q] != '\'') {
			continue
		}
		seen[q] = true
		path := d.Ref.Path
		switch {
		case strings.HasPrefix(path, "node:"):
			if _, ok := stdSpecifiers[path[len("node:"):]]; ok {
				edits = append(edits, fixEdit{q + 1, len("node:"), "tsv:"})
			}
		case bare:
			if _, ok := stdSpecifiers[path]; ok {
				edits = append(edits, fixEdit{q + 1, 0, "tsv:"})
			}
		}
	}
	refIdx := func(r *ModuleRef) int {
		for i, t := range toks {
			if t.Kind == TokString && t.Line == r.Pos.Line && t.Col == r.Pos.Col {
				return i
			}
		}
		return -1
	}
	fail := func(format string, args ...any) (string, int, error) {
		return "", 0, &UnfixableError{file, fmt.Sprintf(format, args...)}
	}
	for _, d := range f.Imports {
		if d.Namespace == "" {
			continue
		}
		i := refIdx(d.Ref)
		if i < 4 || toks[i-4].Kind != PuncStar || toks[i-3].Text != "as" {
			return fail("%d:%d: cannot find the `* as %s` clause", d.Pos.Line, d.Pos.Col, d.Namespace)
		}
		if d.Default != "" {
			return fail("%d:%d: `import %s, * as %s` mixes a default and a namespace; rewrite it by hand", d.Pos.Line, d.Pos.Col, d.Default, d.Namespace)
		}
		star, name := toks[i-4], toks[i-2]
		if _, ok, _ := stdSpec(d.Ref.Path); ok {
			edits = append(edits, fixEdit{at(star), at(name) - at(star), ""}) // `* as ` goes
			continue
		}
		// A user module: list the members used as `ns.member`.
		inImport := func(k int) bool { return k >= i-4 && k <= i-2 }
		members := map[string]bool{}
		var uses []fixEdit
		for k, t := range toks {
			if t.Kind != TokIdent || t.Str != d.Namespace || inImport(k) || (k > 0 && toks[k-1].Kind == PuncDot) {
				continue
			}
			if k+2 >= len(toks) || toks[k+1].Kind != PuncDot || toks[k+2].Kind != TokIdent {
				return fail("%d:%d: %q is used other than as `%s.member`; rewrite the import by hand", t.Line, t.Col, d.Namespace, d.Namespace)
			}
			members[toks[k+2].Str] = true
			uses = append(uses, fixEdit{at(t), at(toks[k+2]) - at(t), ""})
		}
		list := make([]string, 0, len(members))
		for m := range members {
			list = append(list, m)
		}
		sort.Strings(list)
		for k, t := range toks {
			if t.Kind == TokIdent && members[t.Str] && (k == 0 || toks[k-1].Kind != PuncDot) {
				return fail("%d:%d: member %q collides with a local name; rewrite the import by hand", t.Line, t.Col, t.Str)
			}
		}
		end := toks[i-2]
		edits = append(edits, fixEdit{at(star), at(end) + len(end.Text) - at(star), "{ " + strings.Join(list, ", ") + " }"})
		edits = append(edits, uses...)
	}
	for _, r := range f.Stars {
		i := refIdx(r)
		if i < 2 || toks[i-2].Kind != PuncStar {
			return fail("%d:%d: cannot find the `*` of the export", r.Pos.Line, r.Pos.Col)
		}
		var list []string
		if names != nil {
			if list, err = names(r.Path); err != nil {
				return fail("%d:%d: %v", r.Pos.Line, r.Pos.Col, err)
			}
		}
		if list == nil {
			return fail("%d:%d: cannot list the exports of %q; rewrite the export by hand", r.Pos.Line, r.Pos.Col, r.Path)
		}
		edits = append(edits, fixEdit{at(toks[i-2]), 1, "{ " + strings.Join(list, ", ") + " }"})
	}
	sort.Slice(edits, func(i, j int) bool { return edits[i].at > edits[j].at })
	for _, e := range edits {
		source = source[:e.at] + e.add + source[e.at+e.del:]
	}
	return source, len(edits), nil
}
