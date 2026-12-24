package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/diogofranco85/tsx-vm/compiler"
	"github.com/diogofranco85/tsx-vm/vm"
)

// `tsv test` (stage 22); see spec/testing.md.

// testTail runs the registered tests once the file has registered them.
const testTail = "\nimport __tsvtest from \"tsv:test\"\nawait __tsvtest.runAll()\n"

const testUsage = "usage: tsv test [flags] [paths...]"

type testOptions struct {
	paths         []string
	filter        string
	only          bool
	passNoTests   bool
	noDoctests    bool
	realClock     bool
	json          bool
	perms         vm.Permissions
	stdout        io.Writer
	color         bool
	backstop      time.Duration
	permsExplicit bool
	manifest      string
	build         compiler.BuildOptions
	maxMemory     int
}

type testFailure struct {
	Kind     string `json:"kind"`
	Message  string `json:"message"`
	Expected string `json:"expected,omitempty"`
	Received string `json:"received,omitempty"`
	Stack    string `json:"stack,omitempty"`
}

type testResult struct {
	Name  string       `json:"name"`
	State string       `json:"state"` // pass, fail, skip, todo
	Ms    int          `json:"ms"`
	Fail  *testFailure `json:"failure,omitempty"`
	index int          // the runner's index of the test
}

// lateFault is what a fault becomes once its test was reported as passing.
func lateFault(msg string) *testFailure {
	return &testFailure{Kind: "UnhandledError", Message: firstLine(msg), Stack: msg}
}

type fileResult struct {
	File   string       `json:"file"`
	Tests  []testResult `json:"tests"`
	Err    string       `json:"error,omitempty"`
	Out    string       `json:"stdout,omitempty"`
	ErrOut string       `json:"stderr,omitempty"`
	Hooks  []string     `json:"hookFailures,omitempty"`
	Ms     int          `json:"ms"`
}

func parseTestArgs(args []string) (*testOptions, error) {
	o := &testOptions{stdout: os.Stdout, backstop: 10 * time.Second}
	// TSV_TEST_BACKSTOP overrides the wall-clock backstop (a Go duration);
	// the tests of the runner itself use it to stay fast.
	if d, err := time.ParseDuration(os.Getenv("TSV_TEST_BACKSTOP")); err == nil && d > 0 {
		o.backstop = d
	}
	var pf permFlags
	for i := 0; i < len(args); i++ {
		a := args[i]
		if ok, err := pf.take(a); err != nil {
			return nil, err
		} else if ok {
			continue
		}
		switch {
		case a == "-t" || a == "--testNamePattern":
			if i+1 >= len(args) {
				return nil, fmt.Errorf("%s needs a name filter", a)
			}
			o.filter = args[i+1]
			i++
		case a == "--max-memory":
			n := 0
			if i+1 < len(args) {
				n, _ = strconv.Atoi(args[i+1])
			}
			if n <= 0 {
				return nil, errors.New("--max-memory needs a positive number of bytes")
			}
			o.maxMemory = n
			i++
		case a == "--only":
			o.only = true
		case a == "--pass-with-no-tests":
			o.passNoTests = true
		case a == "--no-doctests":
			o.noDoctests = true
		case a == "--real-clock":
			o.realClock = true
		case a == "--reporter=json":
			o.json = true
		case a == "--reporter=default":
		case strings.HasPrefix(a, "-"):
			return nil, fmt.Errorf("unknown flag %q\n%s", a, testUsage)
		default:
			o.paths = append(o.paths, a)
		}
	}
	if len(o.paths) == 0 {
		o.paths = []string{"."}
	}
	// Every path must belong to the same manifest (or none): one run, one
	// permission set. ponytail: resolving per path would need a set per file.
	var rp *resolved
	for _, path := range o.paths {
		dir := path
		if st, err := os.Stat(dir); err == nil && !st.IsDir() {
			dir = filepath.Dir(dir)
		}
		r, err := resolvePerms(dir, &pf, "test")
		if err != nil {
			return nil, err
		}
		if rp != nil && (rp.manifest == nil) != (r.manifest == nil) || rp != nil && rp.manifest != nil && rp.manifest.Dir != r.manifest.Dir {
			return nil, fmt.Errorf("the paths %s and %s belong to different tsv.package.json files; run `tsv test` once per project", o.paths[0], path)
		}
		if rp == nil {
			rp = r
		}
	}
	o.perms, o.manifest, o.build = rp.perms, "", rp.buildDev()
	if rp.manifest != nil {
		o.manifest = rp.manifest.Path()
	}
	if st, err := os.Stdout.Stat(); err == nil && st.Mode()&os.ModeCharDevice != 0 && os.Getenv("NO_COLOR") == "" {
		o.color = true
	}
	return o, nil
}

// discover returns the test files and the files whose doctests run.
func discover(paths []string, doctests bool) (tests, docs []string, err error) {
	cache, _ := compiler.CacheDir()
	cache, _ = filepath.Abs(cache)
	seen := map[string]bool{}
	add := func(path string) {
		if seen[path] {
			return
		}
		seen[path] = true
		switch {
		case strings.HasSuffix(path, ".test.tsv"):
			tests = append(tests, path)
		case doctests && strings.HasSuffix(path, ".tsv") && !strings.HasSuffix(path, ".d.tsv"):
			docs = append(docs, path)
		}
	}
	for _, root := range paths {
		info, err := os.Stat(root)
		if err != nil {
			return nil, nil, err
		}
		if !info.IsDir() {
			add(root)
			continue
		}
		err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() && path != root {
				abs, _ := filepath.Abs(path)
				if strings.HasPrefix(d.Name(), ".") || d.Name() == "vendor" || abs == cache {
					return filepath.SkipDir
				}
			}
			if !d.IsDir() {
				add(path)
			}
			return nil
		})
		if err != nil {
			return nil, nil, err
		}
	}
	sort.Strings(tests)
	sort.Strings(docs)
	return tests, docs, nil
}

func cmdTest(args []string) error {
	if done, err := testWorkspace(args); done {
		return err
	}
	o, err := parseTestArgs(args)
	if err != nil {
		return err
	}
	tests, docs, err := discover(o.paths, !o.noDoctests)
	if err != nil {
		return err
	}
	var results []fileResult
	start := time.Now()
	for _, f := range tests {
		src, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		results = append(results, runTestSource(o, f, f, string(src)+testTail))
	}
	for _, f := range docs {
		src, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		for _, b := range docBlocks(string(src)) {
			name := fmt.Sprintf("%s:%d doctest", f, b.Line)
			// The block is compiled as a file next to the documented one, so
			// `import "./lib.tsv"` means the same there and no cycle arises.
			entry := filepath.Join(filepath.Dir(f), "doctest.tsv")
			code, err := docSource(b, name, f)
			if err != nil {
				results = append(results, fileResult{File: name, Err: err.Error()})
				continue
			}
			r := runTestSource(o, name, entry, code)
			r.Err = docError(r.Err, f, b)
			results = append(results, r)
		}
	}
	elapsed := time.Since(start)
	sum := summarize(results)
	if o.json {
		if err := writeJSON(o.stdout, results, sum, elapsed); err != nil {
			return err
		}
	} else {
		printReport(o, results, sum, elapsed)
	}
	switch {
	case sum.failed > 0 || sum.fileErrors > 0 || sum.hooks > 0:
		os.Exit(1)
	case sum.total() == 0 && len(results) == 0 && !o.passNoTests:
		if !o.json {
			fmt.Fprintln(os.Stderr, "no test files found (looked for *.test.tsv); use --pass-with-no-tests to allow it")
		}
		os.Exit(1)
	case sum.total() == 0 && !o.passNoTests:
		if !o.json {
			fmt.Fprintln(os.Stderr, "no tests ran; use --pass-with-no-tests to allow it")
		}
		os.Exit(1)
	}
	return nil
}

// runTestSource compiles one program (a test file with the runner call
// appended, or a doctest) and runs it until it reports `end`. A test that
// hangs or crashes the program is failed and the run starts again without the
// tests already reported, so one bad test never hides the others.
//
// ponytail: a restart runs beforeAll hooks and the file's top level again.
func runTestSource(o *testOptions, label, path, source string) fileResult {
	res := fileResult{File: label}
	restoreGC := compileGC()
	prog, uses, err := compiler.BuildSourceUses(path, source, o.build)
	if err == nil && uses["di"] {
		// The container is put back after every test, so the isolation call
		// must run before the runner starts.
		// Appended, never prepended, so the user's line numbers hold.
		isolated := strings.Replace(source, "await __tsvtest.runAll()", "import __tsvdi from \"tsv:test/di\"\n__tsvdi.isolateContainer()\nawait __tsvtest.runAll()", 1)
		prog, _, err = compiler.BuildSourceUses(path, isolated, o.build)
	}
	restoreGC()
	if err != nil {
		res.Err = err.Error()
		return res
	}
	t0 := time.Now()
	done := map[int]bool{}
	for attempt := 0; attempt < 1000; attempt++ {
		before := len(res.Tests)
		finished, pending := runOnce(o, prog, path, &res, done)
		if finished {
			break
		}
		if pending == nil {
			break // the program failed outside any test: res.Err says how
		}
		if len(res.Tests) == before && done[pending.index] {
			break
		}
	}
	res.Ms = int(time.Since(t0) / time.Millisecond)
	return res
}

type pendingTest struct {
	index   int
	name    string
	timeout int
}

// runOnce runs the program once. It returns whether the runner said `end`
// and, when it did not, the test that was running when the program stopped.
func runOnce(o *testOptions, prog *vm.Program, path string, res *fileResult, done map[int]bool) (bool, *pendingTest) {
	var out, errOut strings.Builder
	var interrupt atomic.Bool
	// faults waits, by test tag, for the runner to ask when that test ends.
	faults := map[int][]string{}
	var pending *pendingTest
	var backstop *time.Timer
	finished := false
	stop := func() {
		if backstop != nil {
			backstop.Stop()
			backstop = nil
		}
	}
	defer stop()
	skip := make([]string, 0, len(done))
	for i := range done {
		skip = append(skip, strconv.Itoa(i))
	}
	sort.Strings(skip)
	only := "0"
	if o.only {
		only = "1"
	}
	host := &vm.Host{Perms: o.perms, Manifest: o.manifest, Args: []string{path}}
	if envFiles, err := manifestEnvFiles(path); err == nil && len(envFiles) > 0 {
		if defaults, err := vm.EnvFileDefaults(envFiles); err == nil {
			host.EnvDefaults = defaults
		}
	}
	host.Test = &vm.TestHost{
		Args:   []string{o.filter, only, strings.Join(skip, ",")},
		Faults: func(tag int) []string { f := faults[tag]; delete(faults, tag); return f },
		Event: func(f []string) {
			switch f[0] {
			case "start":
				idx, _ := strconv.Atoi(f[1])
				ms, _ := strconv.Atoi(f[3])
				pending = &pendingTest{idx, f[2], ms}
				wait := o.backstop
				if o.realClock {
					wait += time.Duration(ms) * time.Millisecond
				}
				stop()
				backstop = time.AfterFunc(wait, func() { interrupt.Store(true) })
			case "test":
				stop()
				idx, _ := strconv.Atoi(f[1])
				ms, _ := strconv.Atoi(f[4])
				t := testResult{Name: f[2], State: f[3], Ms: ms, index: idx}
				if len(f) >= 10 {
					t.Fail = &testFailure{Kind: f[5], Message: f[6], Expected: f[7], Received: f[8], Stack: f[9]}
				}
				res.Tests = append(res.Tests, t)
				done[idx] = true
				pending = nil
			case "hook":
				res.Hooks = append(res.Hooks, fmt.Sprintf("%s (%s): %s", f[1], f[2], f[3]+": "+f[4]))
			case "end":
				finished = true
			}
		},
	}
	opts := vm.Options{Host: host, Interrupt: &interrupt, OnFault: func(err error, tag int) bool {
		switch {
		case tag == 0:
			res.Err += "uncaught error outside any test: " + err.Error() + "\n"
		case done[tag-1]:
			// The test passed before the fault came: it fails after the fact.
			for i := range res.Tests {
				if t := &res.Tests[i]; t.index == tag-1 {
					t.State, t.Fail = "fail", lateFault(err.Error())
				}
			}
		default:
			faults[tag] = append(faults[tag], err.Error())
		}
		return true
	}}
	opts.MemoryLimit = o.maxMemory
	if !o.realClock {
		clock := vm.NewVirtualClock()
		opts.Clock = clock
		// Date.now follows the virtual clock, from a fixed start, so a test
		// that sleeps sees the time pass. ponytail: the clock keeps advancing
		// from test to test; a test measures differences, never absolutes.
		epoch := float64(time.Now().UnixMilli())
		host.Now = func() float64 { return epoch + clock.Now() }
	}
	err := vm.RunWith(prog, &out, &errOut, opts)
	res.Out += out.String()
	res.ErrOut += errOut.String()
	var exit *vm.ExitError
	if finished || errors.As(err, &exit) && pending == nil {
		return true, nil
	}
	reason := "the program ended before the test finished"
	var dead *vm.Deadlock
	switch {
	case errors.Is(err, vm.ErrInterrupted):
		reason = fmt.Sprintf("the test did not finish within the wall-clock backstop of %s: it never gives the scheduler a turn (an endless loop?)", o.backstop)
	case errors.As(err, &dead):
		reason = dead.Report
	case err != nil:
		reason = err.Error()
	}
	if pending == nil {
		res.Err = reason
		return false, nil
	}
	kind := "Error"
	if dead != nil {
		kind = "Deadlock"
	}
	res.Tests = append(res.Tests, testResult{Name: pending.name, State: "fail", Fail: &testFailure{Kind: kind, Message: firstLine(reason), Stack: reason}})
	done[pending.index] = true
	return false, pending
}

func firstLine(s string) string { return strings.SplitN(s, "\n", 2)[0] }

type summary struct {
	files, passed, failed, skipped, todo, fileErrors, hooks int
}

func (s summary) total() int { return s.passed + s.failed + s.skipped + s.todo }

func summarize(rs []fileResult) summary {
	var s summary
	for _, r := range rs {
		s.files++
		if r.Err != "" {
			s.fileErrors++
		}
		s.hooks += len(r.Hooks)
		for _, t := range r.Tests {
			switch t.State {
			case "pass":
				s.passed++
			case "fail":
				s.failed++
			case "skip":
				s.skipped++
			case "todo":
				s.todo++
			}
		}
	}
	return s
}

func writeJSON(w io.Writer, rs []fileResult, s summary, d time.Duration) error {
	if rs == nil {
		rs = []fileResult{}
	}
	for i := range rs {
		if rs[i].Tests == nil {
			rs[i].Tests = []testResult{}
		}
	}
	doc := map[string]any{
		"files": rs,
		"summary": map[string]int{
			"files": s.files, "passed": s.passed, "failed": s.failed, "skipped": s.skipped,
			"todo": s.todo, "fileErrors": s.fileErrors, "ms": int(d / time.Millisecond),
		},
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(doc)
}

// The frame name may hold parentheses (a generic instance: `a<() => void>`),
// so the name runs lazily up to the last " (file:line)".
var frameRe = regexp.MustCompile(`^\s*at (?:async )?(.+) \((?:([^()]+?):)?(?:line )?(\d+)\)$`)

// location finds the first frame of a failure that is the user's code (not the
// library's), as file:line, and the column of the first `expect` on that line.
//
// ponytail: the line table has no columns, so the column is where `expect(`
// starts on the failing line, which is right for the usual one-assertion line.
func location(stack, file string) string {
	for _, line := range strings.Split(stack, "\n") {
		m := frameRe.FindStringSubmatch(line)
		if m == nil || strings.HasPrefix(m[2], "@std/") || strings.HasPrefix(m[1], "<") && m[2] == "" {
			continue
		}
		path := file
		if m[2] != "" && m[2] != filepath.Base(file) {
			path = filepath.Join(filepath.Dir(file), filepath.FromSlash(m[2]))
		}
		n, _ := strconv.Atoi(m[3])
		col := 1
		if src, err := os.ReadFile(path); err == nil {
			if lines := strings.Split(string(src), "\n"); n >= 1 && n <= len(lines) {
				if i := strings.Index(lines[n-1], "expect"); i >= 0 {
					col = i + 1
				}
			}
		}
		return fmt.Sprintf("%s:%d:%d", path, n, col)
	}
	return ""
}

func printReport(o *testOptions, rs []fileResult, s summary, d time.Duration) {
	w := o.stdout
	paint := func(code, text string) string {
		if o.color {
			return "\x1b[" + code + "m" + text + "\x1b[0m"
		}
		return text
	}
	for _, r := range rs {
		fmt.Fprintln(w, r.File)
		if r.Err != "" {
			fmt.Fprintf(w, "  %s %s\n", paint("31", "✗"), strings.ReplaceAll(r.Err, "\n", "\n    "))
		}
		for _, t := range r.Tests {
			switch t.State {
			case "pass":
				fmt.Fprintf(w, "  %s %s %s\n", paint("32", "✓"), t.Name, paint("2", fmt.Sprintf("(%dms)", t.Ms)))
			case "fail":
				fmt.Fprintf(w, "  %s %s %s\n", paint("31", "✗"), t.Name, paint("2", fmt.Sprintf("(%dms)", t.Ms)))
			case "skip":
				fmt.Fprintf(w, "  %s %s\n", paint("33", "○"), t.Name+" (skipped)")
			case "todo":
				fmt.Fprintf(w, "  %s %s\n", paint("36", "✎"), t.Name+" (todo)")
			}
		}
		if r.Out != "" {
			fmt.Fprintf(w, "  stdout:\n    %s\n", strings.ReplaceAll(strings.TrimRight(r.Out, "\n"), "\n", "\n    "))
		}
		if r.ErrOut != "" {
			fmt.Fprintf(w, "  stderr:\n    %s\n", strings.ReplaceAll(strings.TrimRight(r.ErrOut, "\n"), "\n", "\n    "))
		}
	}
	if s.failed > 0 || hasHookFailures(rs) {
		fmt.Fprintln(w, "\nFailures")
	}
	for _, r := range rs {
		for _, h := range r.Hooks {
			fmt.Fprintf(w, "\n%s %s > %s\n", paint("31", "FAIL"), r.File, h)
		}
		for _, t := range r.Tests {
			if t.Fail == nil {
				continue
			}
			fmt.Fprintf(w, "\n%s %s > %s\n%s: %s\n", paint("31", "FAIL"), r.File, t.Name, t.Fail.Kind, t.Fail.Message)
			if t.Fail.Expected != "" || t.Fail.Received != "" {
				fmt.Fprintf(w, "\n%s\n%s\n", paint("2", "- Expected  + Received"), lineDiff(t.Fail.Expected, t.Fail.Received, o.color))
			}
			if loc := location(t.Fail.Stack, r.File); loc != "" && t.Fail.Kind != "TestTimeout" && !strings.HasSuffix(loc, "doctest.tsv") && !strings.Contains(loc, "doctest.tsv:") {
				fmt.Fprintf(w, "\n at %s\n", loc)
			}
			if t.Fail.Stack != "" && t.Fail.Kind != "AssertionError" && t.Fail.Kind != "TestTimeout" && t.Fail.Kind != "UnhandledError" {
				fmt.Fprintf(w, "\n%s\n", t.Fail.Stack)
			}
		}
	}
	line := fmt.Sprintf("\nFiles %d | Tests %d passed, %d failed, %d skipped", s.files, s.passed, s.failed, s.skipped+s.todo)
	if s.fileErrors > 0 {
		line += fmt.Sprintf(" | %d file(s) with errors", s.fileErrors)
	}
	if s.hooks > 0 {
		line += fmt.Sprintf(" | %d hook failure(s)", s.hooks)
	}
	fmt.Fprintf(w, "%s | Time %dms\n", line, int(d/time.Millisecond))
}

func hasHookFailures(rs []fileResult) bool {
	for _, r := range rs {
		if len(r.Hooks) > 0 {
			return true
		}
	}
	return false
}

// testWorkspace is `tsv test` at the root of a workspace (stage 59c): no path,
// or only the root itself, runs the tests of every member, each with its own
// manifest and permissions, and fails if any member does. done is false when
// the working directory is not a workspace root.
func testWorkspace(args []string) (done bool, err error) {
	proj, perr := compiler.FindProject(".")
	if perr != nil || proj.Manifest == nil || proj.Manifest.ProjectType() != compiler.TypeWorkspace {
		return false, nil
	}
	var flags []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-t" || a == "--testNamePattern" || a == "--max-memory":
			flags = append(flags, a)
			if i+1 < len(args) {
				i++
				flags = append(flags, args[i])
			}
		case strings.HasPrefix(a, "-"):
			flags = append(flags, a)
		default:
			if abs, aerr := filepath.Abs(a); aerr != nil || abs != filepath.Clean(proj.Manifest.Dir) {
				return false, nil // a path inside the workspace: the usual run, under its own manifest
			}
		}
	}
	exe, err := os.Executable()
	if err != nil {
		return true, err
	}
	members := proj.Manifest.MemberDirs()
	failed := 0
	for _, dir := range members {
		rel := dir
		if wd, werr := os.Getwd(); werr == nil {
			if r, rerr := filepath.Rel(wd, dir); rerr == nil {
				rel = r
			}
		}
		fmt.Fprintf(os.Stderr, "== %s\n", filepath.ToSlash(rel))
		cmd := exec.Command(exe, append(append([]string{"test", "--pass-with-no-tests"}, flags...), rel)...)
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		if cmd.Run() != nil {
			failed++
		}
	}
	if failed > 0 {
		return true, fmt.Errorf("tests failed in %d of %d workspace members", failed, len(members))
	}
	return true, nil
}
