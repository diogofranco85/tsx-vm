package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/diogofranco85/tsx-vm/compiler"
)

// cmdFix implements `tsv fix [--check] [--bare] [path...]` (spec/fix.md).
func cmdFix(args []string) error {
	check, bare := false, false
	var paths []string
	for _, a := range args {
		switch a {
		case "--check":
			check = true
		case "--bare":
			bare = true
		default:
			paths = append(paths, a)
		}
	}
	if len(paths) == 0 {
		paths = []string{"."}
	}
	files, err := fmtFiles(paths)
	if err != nil {
		return err
	}
	failed := 0
	for _, path := range files {
		if skipFix(path) {
			continue
		}
		changed, err := fixFile(path, check, bare)
		var unfixable *compiler.UnfixableError
		if errors.As(err, &unfixable) {
			fmt.Fprintln(os.Stderr, "cannot fix:", err)
			failed++
		} else if err != nil {
			fmt.Fprintln(os.Stderr, "skipped:", err) // unparsable files are skipped, not a failure (some examples are broken on purpose)
		} else if changed {
			fmt.Println(path)
			if check {
				failed++
			}
		}
	}
	if failed > 0 {
		os.Exit(1)
	}
	return nil
}

// skipFix reports whether path is under a vendor/ directory, which belongs to
// other people.
func skipFix(path string) bool {
	for _, part := range strings.Split(filepath.ToSlash(path), "/") {
		if part == "vendor" {
			return true
		}
	}
	return false
}

func fixFile(path string, check, bare bool) (bool, error) {
	src, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	name, slash := filepath.Base(path), filepath.ToSlash(path)
	if strings.Contains(slash, "/stdlib/") || strings.HasPrefix(slash, "stdlib/") {
		name = "@std/" + name // as fmt: the stdlib syntax
	}
	text, n, err := compiler.Fix(string(src), name, bare, func(spec string) ([]string, error) { return compiler.ExportNames(path, spec) })
	if err != nil {
		return false, err
	}
	if n == 0 || check {
		return n > 0, nil
	}
	return true, writeAtomic(path, text)
}

// writeAtomic replaces path with text through a temporary file and a rename,
// keeping the file's permissions. A symbolic link at path is replaced by the
// file, never written through (the link may point outside the project).
func writeAtomic(path, text string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tsv-fix-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString(text); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), info.Mode().Perm()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
