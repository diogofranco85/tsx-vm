package main

import (
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/diogofranco85/tsx-vm/compiler"
)

// cmdFmt implements `tsv fmt [--check] [path...]` (spec/format.md).
func cmdFmt(args []string) error {
	check := false
	var paths []string
	for _, a := range args {
		if a == "--check" {
			check = true
		} else {
			paths = append(paths, a)
		}
	}
	if len(paths) == 1 && paths[0] == "-" {
		return fmtStdin(os.Stdin, os.Stdout)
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
		changed, err := fmtFile(path, check)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			failed++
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

func fmtStdin(in io.Reader, out io.Writer) error {
	src, err := io.ReadAll(in)
	if err != nil {
		return err
	}
	text, err := compiler.Format(string(src), "<stdin>")
	if err != nil {
		return err
	}
	_, err = io.WriteString(out, text)
	return err
}

// fmtFiles expands directories into the .tsv files below them. Native
// declarations (.d.tsv) and hidden directories are skipped.
func fmtFiles(paths []string) ([]string, error) {
	var files []string
	for _, root := range paths {
		info, err := os.Stat(root)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			files = append(files, root)
			continue
		}
		err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			switch {
			case err != nil:
				return err
			case d.IsDir() && path != root && strings.HasPrefix(d.Name(), "."):
				return filepath.SkipDir
			case !d.IsDir() && strings.HasSuffix(path, ".tsv") && !strings.HasSuffix(path, ".d.tsv"):
				files = append(files, path)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return files, nil
}

// fmtFile formats one file, rewriting it unless check is set, and reports
// whether its text changes.
func fmtFile(path string, check bool) (bool, error) {
	src, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	name, slash := filepath.Base(path), filepath.ToSlash(path)
	if strings.Contains(slash, "/stdlib/") || strings.HasPrefix(slash, "stdlib/") {
		name = "@std/" + name // standard-library sources use the stdlib syntax (native declarations, rest parameters)
	}
	text, err := compiler.Format(string(src), name)
	if err != nil {
		return false, err
	}
	if bytes.Equal(src, []byte(text)) {
		return false, nil
	}
	if check {
		return true, nil
	}
	return true, os.WriteFile(path, []byte(text), 0o644)
}
