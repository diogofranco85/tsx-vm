package compiler

import (
	"encoding/json"
	"io/fs"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// tsv.autoImport (stage 35, spec/modules.md): files the manifest lists enter
// the program as if the entry began with `import "<file>"` for each. The
// globs are matched at compile time against the manifest directory; nothing
// is read at run time.

// AutoImport is the parsed "autoImport" section of the root manifest.
type AutoImport struct {
	Include, Exclude []string
}

// parseAutoImport validates the section; errors point at the offending key.
func parseAutoImport(file, src string, raw json.RawMessage) (*AutoImport, error) {
	offs := keyOffsets(src)
	at := func(k ...string) int { return offs[strings.Join(append([]string{"tsv", "autoImport"}, k...), "\x00")] }
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil || isNull(raw) {
		return nil, posErr(file, src, at(), "\"autoImport\" must be an object with \"include\" and \"exclude\"")
	}
	if err := rejectUnknownKeys(file, src, top, []string{"include", "exclude"}, "\"autoImport\""); err != nil {
		return nil, err
	}
	out := &AutoImport{}
	for key, dst := range map[string]*[]string{"include": &out.Include, "exclude": &out.Exclude} {
		r, ok := top[key]
		if !ok {
			continue
		}
		if err := json.Unmarshal(r, dst); err != nil || isNull(r) {
			return nil, posErr(file, src, at(key), "%q must be a list of strings", key)
		}
		for _, p := range *dst {
			if err := checkGlob(p); err != "" {
				return nil, posErr(file, src, at(key), "%q pattern %q %s", key, p, err)
			}
		}
	}
	return out, nil
}

// checkGlob returns why a pattern is not valid, "" when it is.
func checkGlob(p string) string {
	if p == "" {
		return "is empty"
	}
	if strings.HasPrefix(p, "/") || filepath.IsAbs(p) || strings.Contains(p, `\`) {
		return "must be relative to the manifest directory, with forward slashes"
	}
	depth := 0
	for _, seg := range strings.Split(p, "/") {
		switch seg {
		case "..":
			if depth--; depth < 0 {
				return "leaves the manifest directory"
			}
		case ".", "":
		default:
			depth++
			if _, err := path.Match(seg, ""); err != nil {
				return "is malformed: " + err.Error()
			}
		}
	}
	return ""
}

func globSegs(p string) []string {
	var out []string
	for _, s := range strings.Split(p, "/") {
		switch s {
		case "", ".":
		case "..":
			out = out[:len(out)-1] // checkGlob guarantees there is a segment
		default:
			out = append(out, s)
		}
	}
	return out
}

// globMatch reports whether the slash-separated name matches pat: `*` and `?`
// stay inside a segment, a `**` segment matches any number of directories.
func globMatch(pat, name []string) bool {
	if len(pat) == 0 {
		return len(name) == 0
	}
	if pat[0] == "**" {
		for i := 0; i <= len(name); i++ {
			if globMatch(pat[1:], name[i:]) {
				return true
			}
		}
		return false
	}
	if len(name) == 0 {
		return false
	}
	ok, _ := path.Match(pat[0], name[0])
	return ok && globMatch(pat[1:], name[1:])
}

// matchesAny: for exclude, a pattern that names a directory also takes
// everything below it, so each directory prefix of the file is tried too.
func excluded(pats [][]string, name []string) bool {
	for _, p := range pats {
		for n := 1; n <= len(name); n++ {
			if globMatch(p, name[:n]) {
				return true
			}
		}
	}
	return false
}

// Files lists, sorted by path, the .tsv files under dir that include matches
// and exclude does not. vendor/, node_modules/ and dot directories are never
// entered. Exclude always wins.
func (a *AutoImport) Files(dir string) ([]string, error) {
	if a == nil || len(a.Include) == 0 {
		return nil, nil
	}
	var inc, exc [][]string
	for _, p := range a.Include {
		inc = append(inc, globSegs(p))
	}
	for _, p := range a.Exclude {
		exc = append(exc, globSegs(p))
	}
	var out []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if n := d.Name(); p != dir && (strings.HasPrefix(n, ".") || n == "vendor" || n == "node_modules") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".tsv") || !d.Type().IsRegular() {
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		name := strings.Split(filepath.ToSlash(rel), "/")
		hit := false
		for _, g := range inc {
			if globMatch(g, name) {
				hit = true
				break
			}
		}
		if hit && !excluded(exc, name) {
			out = append(out, p)
		}
		return nil
	})
	sort.Slice(out, func(i, j int) bool { return filepath.ToSlash(out[i]) < filepath.ToSlash(out[j]) })
	return out, err
}

// AutoImportFiles lists the files the manifest governing entry auto-imports
// (absolute paths, without the entry itself); on is false when it has no
// autoImport. `tsv dev` compares the list at each poll to see a new file.
func AutoImportFiles(entry string) (files []string, on bool, err error) {
	abs, err := filepath.Abs(entry)
	if err != nil {
		return nil, false, err
	}
	proj, err := FindProject(filepath.Dir(abs))
	if err != nil || proj.Manifest == nil || proj.Manifest.Auto == nil {
		return nil, false, err
	}
	all, err := proj.Manifest.Auto.Files(proj.Manifest.Dir)
	for _, f := range all {
		if f != abs {
			files = append(files, f)
		}
	}
	return files, true, err
}

// loadAuto loads the auto-imported modules of the root project, in order.
func (l *loader) loadAuto(entry *Module) error {
	man := l.local.man
	if man == nil || man.Auto == nil {
		return nil
	}
	files, err := man.Auto.Files(man.Dir)
	if err != nil {
		return newError(man.File, 1, 1, "autoImport: %v", err)
	}
	matched := false
	for _, f := range files {
		matched = matched || f == entry.Key
	}
	for _, f := range files {
		if f == entry.Key {
			continue
		}
		m, ok := l.mods[f]
		if !ok {
			src, err := l.read(f)
			if err != nil {
				return newError(man.File, 1, 1, "autoImport: cannot read %s: %v", l.displayName(f), err)
			}
			if m, err = l.parse(f, l.displayName(f), string(src), l.local); err != nil {
				return err
			}
		}
		// An entry that is itself matched cannot come after a matched file
		// that imports it: that file is skipped (it still loads through the
		// entry's import chain).
		if matched && l.reaches(m, entry, map[*Module]bool{}) {
			continue
		}
		entry.deps = append(entry.deps, m)
	}
	return nil
}

// reaches reports whether from imports target, directly or not. Resolution
// errors count as "no": visit reports them later with their position.
func (l *loader) reaches(from, target *Module, seen map[*Module]bool) bool {
	if seen[from] {
		return false
	}
	seen[from] = true
	for _, d := range from.File.Imports {
		dep, err := l.resolve(from, d.Ref)
		if err != nil || dep.Std || dep.File == nil {
			continue
		}
		if dep == target || l.reaches(dep, target, seen) {
			return true
		}
	}
	return false
}
