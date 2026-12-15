package compiler

import (
	"sort"
	"strings"
)

// Fix rewrites the standard-module specifiers of source to the canonical
// `tsv:` form (spec/fix.md): "node:x" always, and a bare "x" too when bare is
// set. Only the specifier text changes; quotes and the rest of the file are
// kept. It returns the new text and how many specifiers it changed.
func Fix(source, file string, bare bool) (string, int, error) {
	f, err := Parse(source, file)
	if err != nil {
		return "", 0, err
	}
	starts := []int{0}
	for i := 0; i < len(source); i++ {
		if source[i] == '\n' {
			starts = append(starts, i+1)
		}
	}
	type edit struct {
		at  int
		del int
		add string
	}
	var edits []edit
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
				edits = append(edits, edit{q + 1, len("node:"), "tsv:"})
			}
		case bare:
			if _, ok := stdSpecifiers[path]; ok {
				edits = append(edits, edit{q + 1, 0, "tsv:"})
			}
		}
	}
	sort.Slice(edits, func(i, j int) bool { return edits[i].at > edits[j].at })
	for _, e := range edits {
		source = source[:e.at] + e.add + source[e.at+e.del:]
	}
	return source, len(edits), nil
}
