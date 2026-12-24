package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/diogofranco85/tsx-vm/compiler"
)

// entrypointFile is the "entrypoint" of the manifest nearest the working
// directory (stage 59d), as a path relative to it when it lies below, for
// `tsv build|run|dev|debug` given no file.
func entrypointFile(cmd string) (string, error) {
	proj, err := compiler.FindProject(".")
	if err != nil {
		return "", err
	}
	if proj.Manifest == nil {
		return "", fmt.Errorf("tsv %s: no file given and no tsv.package.json found; pass the file, or create one with \"entrypoint\": \"./src/main.tsv\"", cmd)
	}
	p := proj.Manifest.EntrypointPath()
	if p == "" {
		return "", fmt.Errorf("tsv %s: no file given and %s has no \"entrypoint\"; pass the file, or add \"entrypoint\": \"./src/main.tsv\" to it", cmd, proj.Manifest.Path())
	}
	if wd, err := os.Getwd(); err == nil {
		if rel, err := filepath.Rel(wd, p); err == nil && filepath.IsLocal(rel) {
			return rel, nil
		}
	}
	return p, nil
}

// libraryEntry is the file `tsv build --lib` uses given none: "main" of the
// manifest, else index.tsv next to it.
func libraryEntry() (string, error) {
	proj, err := compiler.FindProject(".")
	if err != nil {
		return "", err
	}
	m := proj.Manifest
	if m == nil {
		return "", fmt.Errorf("tsv build --lib: no file given and no tsv.package.json found")
	}
	p := filepath.Join(m.Dir, "index.tsv")
	if m.Main != "" {
		p = filepath.Join(m.Dir, filepath.FromSlash(m.Main))
	}
	if st, err := os.Stat(p); err != nil || !st.Mode().IsRegular() {
		return "", fmt.Errorf("tsv build --lib: no file given and %s does not exist; pass the file or set \"main\" in %s", p, m.Path())
	}
	return p, nil
}
