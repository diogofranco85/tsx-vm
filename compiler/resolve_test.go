package compiler

import (
	"strings"
	"testing"
)

func TestExtensionlessImports(t *testing.T) {
	ok := map[string]map[string]string{
		"relative tsv": {"m.tsv": "import { a } from \"./x\"\n", "x.tsv": "export const a = 1\n"},
		"tsv first":    {"m.tsv": "import { a } from \"./x\"\n", "x.tsv": "export const a = 1\n", "x/index.tsv": "export const a = 2\n"},
		"index":        {"m.tsv": "import { a } from \"./x\"\n", "x/index.tsv": "export const a = 1\n"},
		"explicit ext": {"m.tsv": "import { a } from \"./x.tsv\"\n", "x.tsv": "export const a = 1\n"},
		"parent":       {"sub/m.tsv": "import { a } from \"../x\"\n", "x.tsv": "export const a = 1\n"},
	}
	for name, files := range ok {
		entry := "m.tsv"
		if _, sub := files["sub/m.tsv"]; sub {
			entry = "sub/m.tsv"
		}
		if err := link(t, files, entry); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	err := link(t, map[string]string{"m.tsv": "import { a } from \"./x\"\n", "x.tsv": "export const a = 1\n", "x.tsvl": "junk"}, "m.tsv")
	if err == nil || !strings.Contains(err.Error(), "m.tsv:1:19: ambiguous import: both ") || !strings.Contains(err.Error(), "x.tsv and ") || !strings.Contains(err.Error(), "x.tsvl exist") {
		t.Errorf("ambiguity: %v", err)
	}
	err = link(t, map[string]string{"m.tsv": "import { a } from \"./nope\"\n"}, "m.tsv")
	if err == nil || !strings.Contains(err.Error(), `m.tsv:1:19: cannot find module "./nope" (tried nope.tsv, nope.tsvl, nope/index.tsv, nope/index.tsvl)`) {
		t.Errorf("not found: %v", err)
	}
}

func TestStdDefaultIsTheNamespace(t *testing.T) {
	good := "import path from \"tsv:path\"\nimport p2 from \"node:path\"\nimport dotenv from \"tsv:dotenv\"\nimport proc from \"tsv:process\"\ndotenv.config()\nconsole.log(path.join(\"a\", \"b\"), p2.sep, proc.argv.length)\n"
	if err := link(t, map[string]string{"m.tsv": good}, "m.tsv"); err != nil {
		t.Fatal(err)
	}
	if err := link(t, map[string]string{"m.tsv": "import path from \"tsv:path\"\nconst x = path\n"}, "m.tsv"); err == nil {
		t.Error("a namespace is not a value")
	}
}
