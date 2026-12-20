package main_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/diogofranco85/tsx-vm/compiler"
	"github.com/diogofranco85/tsx-vm/vm"
)

// examplePrograms is what `make examples` runs, with its flags.
func examplePrograms(t *testing.T) map[string][]string {
	t.Helper()
	flags := map[string][]string{
		"examples/jobs.tsv":          {"--virtual-clock"},
		"examples/http.tsv":          {"--allow-net=127.0.0.1"},
		"examples/os.tsv":            {"--allow-sys"},
		"examples/child_process.tsv": {"--allow-run"},
		"examples/cluster.tsv":       {"--allow-net=127.0.0.1"},
		"examples/http_app.tsv":      {"--allow-net=127.0.0.1", "--allow-read=examples/http_app_assets"},
		"examples/modules/main.tsv":  {"--allow-env=TSV_ENV", "--env-file=examples/modules/.env"},
	}
	progs := map[string][]string{}
	for _, pat := range []string{"examples/*.tsv", "examples/*/main.tsv"} {
		files, _ := filepath.Glob(filepath.Join("..", pat))
		for _, f := range files {
			rel, _ := filepath.Rel("..", f)
			if strings.HasSuffix(rel, ".test.tsv") || rel == "examples/error.tsv" || rel == "examples/os.tsv" /* reads the load */ || strings.HasPrefix(rel, "examples/lib/") /* imports a .tsvl: whole-program build */ || strings.Contains(rel, "teste-diogo") {
				continue
			}
			progs[rel] = flags[rel]
		}
	}
	return progs
}

// runCapture runs the CLI with a time limit.
func runCapture(dir string, args ...string) (out, errs string, code int, ok bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, tsvBinary, args...)
	cmd.Dir = dir
	var o, e strings.Builder
	cmd.Stdout, cmd.Stderr = &o, &e
	err := cmd.Run()
	if ctx.Err() != nil {
		return "", "", 0, false
	}
	if x, isExit := err.(*exec.ExitError); isExit {
		code = x.ExitCode()
	}
	return o.String(), e.String(), code, true
}

// TestUnitRoundTrip builds each program through the unit pipeline (every module
// compiled in unit mode, split, linked) and runs it next to the whole-program
// build: stdout, stderr and exit code must agree, and the linked program must
// verify.
func TestUnitRoundTrip(t *testing.T) {
	root, _ := filepath.Abs("..")
	progs := examplePrograms(t)
	gen := t.TempDir()
	if out, err := exec.Command("go", "run", "../bench/genproject", "-lines", "5000", "-out", gen).CombinedOutput(); err != nil {
		t.Fatalf("genproject: %v\n%s", err, out)
	}
	progs[filepath.Join(gen, "main.tsv")] = nil
	// Locals of an init that closures capture, a top-level await and an
	// uncaught error, in modules whose inits are joined.
	mini := t.TempDir()
	for name, src := range map[string]string{
		"a.tsv":    "let total = 0;\nfor (let i = 0; i < 3; i++) { const g = () => i * 2; total += g(); }\nexport const a = total;\nconsole.log(\"a\", a);\n",
		"b.tsv":    "import { a } from \"./a\";\nconst fs: (() => number)[] = [];\nfor (let i = 0; i < 3; i++) { fs.push(() => i + a); }\nexport function sum(): number { let s = 0; for (const f of fs) { s += f(); } return s; }\ntry { throw new Error(\"in b\"); } catch (e) { console.log(\"caught\"); }\n",
		"main.tsv": "import { sum } from \"./b\";\nawait Promise.resolve(1);\nconsole.log(sum());\nfunction boom(): void { throw new Error(\"uncaught\"); }\nboom();\n",
	} {
		if err := os.WriteFile(filepath.Join(mini, name), []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	progs[filepath.Join(mini, "main.tsv")] = nil
	tmp := t.TempDir()
	compared := 0
	for path, flags := range progs {
		wantOut, wantErr, wantCode, ok := runCapture(root, append(append([]string{"run"}, flags...), path)...)
		if !ok {
			continue // never ends by itself
		}
		if o2, e2, c2, ok := runCapture(root, append(append([]string{"run"}, flags...), path)...); !ok || o2 != wantOut || e2 != wantErr || c2 != wantCode {
			continue // not deterministic
		}
		prog, err := func() (*vm.Program, error) {
			t.Chdir(root)
			return compiler.BuildFileUnits(path)
		}()
		if err != nil {
			t.Errorf("%s: unit build: %v", path, err)
			continue
		}
		if err := vm.Verify(prog); err != nil {
			t.Errorf("%s: verify: %v", path, err)
			continue
		}
		img, err := prog.Marshal()
		if err != nil {
			t.Errorf("%s: marshal: %v", path, err)
			continue
		}
		bin := filepath.Join(tmp, strings.ReplaceAll(strings.TrimPrefix(path, "/"), "/", "_")+"c")
		if err := os.WriteFile(bin, img, 0o600); err != nil {
			t.Fatal(err)
		}
		gotOut, gotErr, gotCode, ok := runCapture(root, append(append([]string{"run"}, flags...), bin)...)
		if !ok || gotOut != wantOut || gotErr != wantErr || gotCode != wantCode {
			t.Errorf("%s: units and whole program disagree\nwhole: code %d\n%q\n%q\nunits: code %d\n%q\n%q", path, wantCode, wantOut, wantErr, gotCode, gotOut, gotErr)
			continue
		}
		compared++
	}
	if compared < 25 {
		t.Fatalf("only %d programs were compared", compared)
	}
	t.Logf("%d programs compared", compared)
}
