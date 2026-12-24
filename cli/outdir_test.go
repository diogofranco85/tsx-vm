package main_test

import (
	"os"
	"path/filepath"
	"testing"
)

// tsv build writes into tsv.outDir of the manifest; --out-dir and -o win over it.
func TestBuildOutDir(t *testing.T) {
	d := project(t, map[string]string{
		"tsv.package.json": `{"tsv":{"outDir":"dist"}}`,
		"src/a.tsv":        "export function f(): number { return 1 }\n",
	})
	exists := func(rel string) {
		t.Helper()
		if _, err := os.Stat(filepath.Join(d, rel)); err != nil {
			t.Errorf("%s not written: %v", rel, err)
		}
	}
	inDir(t, d, "build", "src/a.tsv")
	exists("dist/a.tsvc")
	inDir(t, d, "build", "--out-dir", "out", "src/a.tsv")
	exists("out/a.tsvc")
	inDir(t, d, "build", "src/a.tsv", "-o", "x.tsvc")
	exists("x.tsvc")
}

func TestBuildLibOutDir(t *testing.T) {
	d := project(t, map[string]string{
		"tsv.package.json": `{"type":"library","tsv":{"outDir":"dist"}}`,
		"src/a.tsv":        "export function f(): number { return 1 }\n",
	})
	inDir(t, d, "build", "--lib", "src/a.tsv")
	for _, f := range []string{"dist/a.tsvl", "dist/a.d.tsv"} {
		if _, err := os.Stat(filepath.Join(d, f)); err != nil {
			t.Errorf("%s not written: %v", f, err)
		}
	}
}
