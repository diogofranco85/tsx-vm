// Command tsv builds, runs and disassembles TSX-VM programs.
package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime/pprof"
	"strconv"
	"strings"
	"time"

	"github.com/diogofranco85/tsx-vm/compiler"
	"github.com/diogofranco85/tsx-vm/debugger"
	"github.com/diogofranco85/tsx-vm/vm"
)

const usage = `tsv - the TSX-VM toolchain

usage:
  tsv run [flags] <file.tsv|file.tsvc> [args...]
                                   compile if needed, then execute
      --allow-read[=paths]  --allow-write[=paths]  --allow-env[=names]  --allow-all
      --allow-net[=host[:port],...]  --allow-sys[=hostname,cpus,...]  --allow-run[=git,ls,...]
                                   grant fs, process.env, network, tsv:os and child process access (denied by default)
      --env-file=<file>             load a .env file before the program runs (repeatable;
                                   the process environment wins, the last file wins among files)
      --gc-stats  --max-memory <bytes>
      --no-cache                    do not use the build cache (.tsv-cache/)
      --no-unit-cache               build the program whole, not from per-module units (TSV_UNIT_CACHE=off)
      --verify                      prove the compiled program with the bytecode verifier before running it
      --virtual-clock               timers fire in due order without real waiting
      --allow-import[=host,...]     remote module hosts (see docs/tooling/permissions.mdx)
      --permission-profile=<name>   add a profile of tsv.package.json "permissions"; flags override the manifest
  tsv permissions list|show|describe|check <file.tsv>
                                   inspect the permissions: profiles, the effective set, what a program needs
  tsv dev [flags] <file.tsv> [args...]
                                   run and reload on every change: a body-only edit applies live
                                   and keeps state, anything else restarts (see docs/tooling/dev.mdx)
      --allow-...  --env-file=<file>  same as run
  tsv test [flags] [paths...]      run *.test.tsv files and the doctests of the other .tsv files (default .)
      -t <name>                     only tests whose full name contains <name>
      --only                        run only tests marked .only (a file with none runs nothing)
      --no-doctests  --pass-with-no-tests  --real-clock  --reporter=json
      --allow-read[=paths] ...      same permission flags as run (denied by default)
  tsv build [--debug|--release] [--timings] [--no-cache] [--no-unit-cache] <file.tsv> [-o out | --out-dir dir]
                                   compile to bytecode (.tsvc); --release drops columns and the
                                   locals table, --debug (the default) keeps them; --out-dir
                                   (or "outDir" in tsv.package.json) picks the folder
  tsv cache dir|clean [file.tsv|dir]
                                   where the build cache of the project lives / empty it
  tsv build --lib [--sign <keyfile>] <file.tsv> [-o out.tsvl | --out-dir dir]
  tsv publish [--sign <key>] [--dry-run] [--tag <name>] [--registry-token-env <NAME>]
                                   build the library and push it to the registry named by
                                   "repository" in tsv.package.json (ghcr.io); versions are immutable
  tsv keygen <name>                write <name>.key (private, 0600) and print the public key
  tsv debug [flags] <file.tsv>     debug a program: a DAP server on stdio (VS Code), or with
      --port <n>                    listen on a TCP port instead
      --repl                        a command line debugger on stdin (see docs/tooling/debug.mdx)
  tsv disasm <file.tsv|file.tsvc>  print readable bytecode
  tsv fmt [--check] [path...]      format .tsv files in place (- reads stdin)
  tsv fix [--check] [--bare] [path...]  rewrite node: imports to tsv:
  tsv lsp                          the language server (LSP over stdio): diagnostics, hover,
                                   definition, completion, outline (see docs/tooling/lsp.mdx)
  tsv repl [--allow-...] [--permission-profile=<name>]
                                   an interactive session on one persistent VM (see docs/tooling/repl.mdx)
  tsv add [--global [--yes]] <module>[@<version>] ... add (or move) remote packages in tsv.package.json and tsv.sum
                                   (aliases: install, i; no version = latest tag); --global of a
                                   "type": "tool" package installs its command in ~/.tsv/bin
  tsv install [--frozen|--global]  download every dependency, write tsv.sum; --frozen fails if it
                                   would change (alias: i)
  tsv remove [--global] <module> ...  drop dependencies from the manifest and tsv.sum (rm, uninstall, un);
                                   --global: uninstall a tool (by command or module)
  tsv update [--global] [module ...]  move dependencies to their latest tag (up); --global: installed tools
  tsv prune                        add the packages the code imports, drop the unused, rewrite tsv.sum
  tsv vendor                       copy every dependency into ./vendor (add/install already do)
  tsv why <module>                 print the chain of requirements that needs a module
  tsv list                         print the requirement graph (ls)
  tsv --version                    print the version, commit and build date

Source files use the .tsv extension; bytecode uses .tsvc.`

func main() {
	var err error
	if name := filepath.Base(os.Args[0]); name != "tsv" && compiler.IsTool(name) {
		err = runTool(name, os.Args[1:]) // started through ~/.tsv/bin/<name> (stage 59b)
	} else {
		err = run(os.Args[1:])
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		var ce *compiler.Error
		if errors.As(err, &ce) {
			fmt.Fprint(os.Stderr, codeFrame(ce))
		}
		os.Exit(1)
	}
}

// codeFrame shows the source lines around a compile error with a caret under
// its column, or "" when the file cannot be read.
func codeFrame(e *compiler.Error) string {
	src, err := os.ReadFile(e.File)
	if err != nil || e.Line < 1 {
		return ""
	}
	lines := strings.Split(string(src), "\n")
	if e.Line > len(lines) {
		return ""
	}
	var b strings.Builder
	w := len(strconv.Itoa(e.Line))
	for n := max(1, e.Line-2); n <= e.Line; n++ {
		fmt.Fprintf(&b, "  %*d | %s\n", w, n, strings.TrimRight(lines[n-1], "\r"))
	}
	line := lines[e.Line-1]
	pad := []rune(line[:min(max(e.Col-1, 0), len(line))]) // Col counts bytes
	for i, r := range pad {
		if r != '\t' {
			pad[i] = ' '
		}
	}
	fmt.Fprintf(&b, "  %*s | %s^\n", w, "", string(pad))
	return b.String()
}

func run(args []string) error {
	if len(args) == 0 {
		fmt.Println(usage)
		return nil
	}

	switch args[0] {
	case "run":
		return cmdRun(args[1:])
	case "__cluster-worker": // started by cluster.fork; see vm/cluster.go
		err := vm.ClusterWorkerMain(os.Stdout, os.Stderr)
		var exit *vm.ExitError
		if errors.As(err, &exit) {
			os.Exit(exit.Code)
		}
		return err
	case "build":
		return cmdBuild(args[1:])
	case "cache":
		return cmdCache(args[1:])
	case "disasm":
		return cmdDisasm(args[1:])
	case "debug":
		return cmdDebug(args[1:])
	case "dev":
		return cmdDev(args[1:])
	case "test":
		return cmdTest(args[1:])
	case "permissions":
		return cmdPermissions(args[1:])
	case "fmt":
		return cmdFmt(args[1:])
	case "fix":
		return cmdFix(args[1:])
	case "lsp":
		return cmdLSP(args[1:])
	case "repl":
		return cmdRepl(args[1:])
	case "keygen":
		return cmdKeygen(args[1:])
	case "publish":
		return cmdPublish(args[1:])
	case "add":
		return cmdAdd(args[1:])
	case "install", "i":
		return cmdInstall(args[1:])
	case "remove", "rm", "uninstall", "un":
		return cmdRemove(args[1:])
	case "update", "up":
		return cmdUpdate(args[1:])
	case "prune":
		return cmdPrune(args[1:])
	case "vendor":
		return cmdVendor(args[1:])
	case "why":
		return cmdWhy(args[1:])
	case "list", "ls":
		return cmdList(args[1:])
	case "get", "tidy", "mod":
		fmt.Fprintf(os.Stderr, "tsv %s was renamed: use %s\n", args[0], renamed[args[0]])
		os.Exit(2)
		return nil
	case "-v", "--version", "version":
		fmt.Println(versionLine())
		return nil
	case "-h", "--help", "help":
		fmt.Println(usage)
		return nil
	default:
		return fmt.Errorf("unknown command %q\n\n%s", args[0], usage)
	}
}

// refuseProgramEntry stops a compiled package from being run, debugged or
// reloaded as a program, whatever it is called or which version wrote it.
func refuseProgramEntry(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return nil // the command reports it
	}
	defer f.Close()
	head := make([]byte, 6)
	n, _ := f.Read(head)
	if compiler.EntryKind(path, head[:n]) == "package" {
		return fmt.Errorf("%s is a compiled package (library), not a program: import it from a .tsv entry file", filepath.Base(path))
	}
	return nil
}

// refuseBuildInput stops `tsv build` from taking bytecode as its input.
func refuseBuildInput(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	head := make([]byte, 6)
	n, _ := f.Read(head)
	return compiler.RefuseBytecodeEntry(path, head[:n])
}

// load produces a program from either a source file or a bytecode image,
// deciding by extension so `tsv run` works on both.
func load(path string, opts ...compiler.BuildOptions) (*vm.Program, error) {
	if !strings.HasSuffix(path, ".tsvc") {
		// Diagnostics name the entry by its base name and every other file
		// relative to the entry's directory, so they stay short and stable.
		return compiler.BuildFile(path, opts...)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	p, err := vm.Unmarshal(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	// An image from a file is not trusted: prove it before it runs.
	if err := vm.Verify(p); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return p, nil
}

// loadCached is load through the build cache. A program the cache served is
// unmarshaled and verified like any image from a file (verified reports it).
func loadCached(file string, bo compiler.BuildOptions, noCache bool) (p *vm.Program, verified bool, err error) {
	var c *compiler.BuildCache
	if !strings.HasSuffix(file, ".tsvc") {
		c = openCache(file, noCache)
	}
	if c == nil {
		if !strings.HasSuffix(file, ".tsvc") {
			p, err = compiler.BuildFile(file, bo)
			return p, false, err
		}
		p, err = load(file, bo)
		return p, false, err
	}
	r, err := c.Build(file, false, bo)
	if err != nil {
		return nil, false, err
	}
	if !r.Hit {
		return r.Program, false, nil
	}
	if p, err = vm.Unmarshal(r.Image); err == nil {
		err = vm.Verify(p)
	}
	if err != nil { // cannot happen for an image this compiler wrote
		return nil, false, fmt.Errorf("build cache: %w (run with --no-cache)", err)
	}
	return p, true, nil
}

func cmdRun(args []string) error {
	const use = "usage: tsv run [flags] <file.tsv|file.tsvc> [args...]"
	var opts vm.Options
	host := &vm.Host{}
	var pf permFlags
	var file string
	var verify, noCache bool
	var rest, envFiles []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if file != "" {
			rest = append(rest, a) // everything after the program is its own
			continue
		}
		if a == "--" { // tsv run [flags] -- args: the program is the manifest's entrypoint
			f, err := entrypointFile("run")
			if err != nil {
				return err
			}
			file, rest = f, append(rest, args[i+1:]...)
			break
		}
		if ok, err := pf.take(a); err != nil {
			return err
		} else if ok {
			continue
		}
		if path, ok := strings.CutPrefix(a, "--env-file="); ok {
			if path == "" {
				return errors.New("--env-file needs a file: --env-file=<file>")
			}
			envFiles = append(envFiles, path)
			continue
		}
		if a == "--env-file" {
			return errors.New("--env-file needs a file: --env-file=<file>")
		}
		switch a {
		case "--verify":
			verify = true
		case "--no-cache":
			noCache = true
		case "--no-unit-cache":
			os.Setenv("TSV_UNIT_CACHE", "off")
		case "--gc-stats":
			opts.Stats = func(s vm.GCStats) { fmt.Fprintln(os.Stderr, s) }
		case "--virtual-clock":
			// Timers jump to their due time instead of sleeping, so a program
			// whose output depends on timer order is exact and instant.
			opts.Clock = vm.NewVirtualClock()
		case "--max-memory":
			if i+1 >= len(args) {
				return fmt.Errorf("--max-memory needs a number of bytes")
			}
			n, err := strconv.Atoi(args[i+1])
			if err != nil || n <= 0 {
				return fmt.Errorf("--max-memory needs a positive number of bytes, got %q", args[i+1])
			}
			opts.MemoryLimit = n
			i++
		default:
			file = a
		}
	}
	if file == "" {
		f, err := entrypointFile("run")
		if err != nil {
			return fmt.Errorf("%w\n%s", err, use)
		}
		file = f
	}
	if err := refuseProgramEntry(file); err != nil {
		return err
	}
	rp, err := resolvePerms(entryDir(file), &pf, "")
	if err != nil {
		return err
	}
	if err := rp.manifest.RequireProgram("tsv run"); err != nil {
		return err
	}
	rp.host(host)
	restoreGC := compileGC()
	p, verified, err := loadCached(file, rp.build(), noCache)
	restoreGC()
	if err != nil {
		return err
	}
	if verify && !verified {
		if err := vm.Verify(p); err != nil {
			return err
		}
	}
	host.Args = append([]string{file}, rest...)
	if len(envFiles) == 0 && !strings.HasSuffix(file, ".tsvc") {
		if envFiles, err = manifestEnvFiles(file); err != nil {
			return err
		}
	}
	if len(envFiles) > 0 {
		defaults, err := vm.EnvFileDefaults(envFiles)
		if err != nil {
			return fmt.Errorf("--env-file: %w", err)
		}
		host.EnvDefaults = defaults
	}
	opts.Host = host
	// TSV_CPUPROFILE=<file> writes a CPU profile for `go tool pprof`. It is
	// stopped right after the run so os.Exit below cannot lose it.
	if prof := os.Getenv("TSV_CPUPROFILE"); prof != "" {
		f, err := os.Create(prof)
		if err != nil {
			return fmt.Errorf("TSV_CPUPROFILE: %w", err)
		}
		defer f.Close()
		if err := pprof.StartCPUProfile(f); err != nil {
			return fmt.Errorf("TSV_CPUPROFILE: %w", err)
		}
	}
	beforeVM()
	err = vm.RunWith(p, os.Stdout, os.Stderr, opts)
	pprof.StopCPUProfile() // no-op when no profile is running
	var exit *vm.ExitError
	if errors.As(err, &exit) {
		os.Exit(exit.Code)
	}
	return err
}

// manifestEnvFiles is the default for --env-file: the "envFiles" of the
// tsv.package.json that governs the entry file, relative to that manifest.
func manifestEnvFiles(entry string) ([]string, error) {
	proj, err := compiler.FindProject(filepath.Dir(entry))
	if err != nil || proj.Manifest == nil {
		return nil, err
	}
	return proj.Manifest.EnvFilePaths()
}

func cmdBuild(args []string) error {
	var src, out, outDir string
	var pf permFlags
	release, lib, timings, noCache := false, false, false, false
	signKey := ""
	for i := 0; i < len(args); i++ {
		if ok, err := pf.take(args[i]); err != nil {
			return err
		} else if ok {
			continue
		}
		switch args[i] {
		case "--timings":
			timings = true
		case "--no-cache":
			noCache = true
		case "--no-unit-cache":
			os.Setenv("TSV_UNIT_CACHE", "off")
		case "--lib":
			lib = true
		case "--sign":
			if i+1 >= len(args) {
				return fmt.Errorf("--sign needs a key file (see tsv keygen)")
			}
			signKey = args[i+1]
			i++
		case "--release":
			release = true
		case "--debug":
			release = false
		case "-o":
			if i+1 >= len(args) {
				return fmt.Errorf("-o needs a file name")
			}
			out = args[i+1]
			i++
		case "--out-dir":
			if i+1 >= len(args) {
				return fmt.Errorf("--out-dir needs a directory")
			}
			outDir = args[i+1]
			i++
		case "--":
		default:
			if src != "" {
				return fmt.Errorf("usage: tsv build [--debug|--release|--lib [--sign key]] [file.tsv] [-o out.tsvc|out.tsvl | --out-dir dir]")
			}
			src = args[i]
		}
	}
	if src == "" {
		var err error
		if lib {
			src, err = libraryEntry()
		} else {
			src, err = entrypointFile("build")
		}
		if err != nil {
			return err
		}
	}
	if err := refuseBuildInput(src); err != nil {
		return err
	}
	rp, err := resolvePerms(entryDir(src), &pf, "")
	if err != nil {
		return err
	}
	if signKey != "" && !lib {
		return fmt.Errorf("--sign only applies to --lib")
	}
	if lib {
		if err := rp.manifest.RequireLibrary("tsv build --lib"); err != nil {
			return err
		}
	} else if err := rp.manifest.RequireProgram("tsv build"); err != nil {
		return err
	}
	// -o wins, then --out-dir, then tsv.outDir of the manifest, then next to the source.
	if outDir == "" && rp.manifest != nil && rp.manifest.TSV.OutDir != "" {
		outDir = filepath.Join(rp.manifest.Dir, rp.manifest.TSV.OutDir)
	}
	if out == "" && outDir != "" {
		if err := os.MkdirAll(outDir, 0o755); err != nil {
			return err
		}
	}
	if lib {
		return buildLib(src, out, outDir, signKey, rp.build())
	}
	if out == "" {
		out = strings.TrimSuffix(src, ".tsv") + ".tsvc"
		if outDir != "" {
			out = filepath.Join(outDir, filepath.Base(out))
		}
	}
	bo := rp.build()
	var tm compiler.Timings
	if timings {
		bo.Timings = &tm
	}
	restoreGC := compileGC()
	defer restoreGC()
	var p *vm.Program
	var image []byte
	hit := false
	if c := openCache(src, noCache); c != nil {
		r, err := c.Build(src, release, bo)
		if err != nil {
			return err
		}
		p, image, hit = r.Program, r.Image, r.Hit
	} else {
		if p, err = compiler.BuildFile(src, bo); err != nil {
			return err
		}
		if release {
			p = p.Release()
		}
		t0 := time.Now()
		if image, err = p.Marshal(); err != nil {
			return err
		}
		tm.Marshal = time.Since(t0)
	}
	t0 := time.Now()
	if err := os.WriteFile(out, image, 0o644); err != nil {
		return err
	}
	fmt.Printf("wrote %s (%d bytes)\n", out, len(image))
	if timings {
		tWrite := time.Since(t0)
		if hit {
			fmt.Fprintf(os.Stderr, "timings: cache hit: lookup %v, write %v (nothing compiled)\n", tm.Cache, tWrite)
			return nil
		}
		if u := tm.Units; u != nil {
			if u.Fallback != "" {
				fmt.Fprintf(os.Stderr, "timings: whole-program build (%s)\n", u.Fallback)
			} else {
				fmt.Fprintf(os.Stderr, "timings: units: %d modules, %d reused, %d compiled in %d rounds (fast: %v); load %v, read %v, check %v, codegen %v, split %v, link %v, store %v\n",
					u.Modules, u.Reused, u.Compiled, u.Rounds, u.Fast, u.Load, u.Read, u.Check, u.Codegen, u.Split, u.Link, u.Store)
			}
		}
		t0 = time.Now()
		verr := vm.Verify(p)
		fmt.Fprintf(os.Stderr, "timings: load(read+parse) %v, check %v, codegen %v, marshal %v, write %v (verify, not part of build: %v, err=%v)\n",
			tm.Load, tm.Check, tm.Codegen, tm.Marshal, tWrite, time.Since(t0), verr)
	}
	return nil
}

// buildLib is `tsv build --lib`: the library's .tsvl and the .d.tsv next to
// it, checked the way a consumer would link them.
func buildLib(src, out, outDir, signKey string, opts compiler.BuildOptions) error {
	r, err := compiler.BuildLibrary(src, opts)
	if err != nil {
		return err
	}
	if outDir == "" {
		outDir = filepath.Dir(src)
	}
	if out == "" {
		out = filepath.Join(outDir, r.Name+compiler.LibSuffix)
	}
	tsvl, dtsv, err := compiler.WriteLibrary(r, out)
	if err != nil {
		return err
	}
	if err := compiler.CheckLibrary(tsvl); err != nil {
		os.Remove(tsvl)
		os.Remove(dtsv)
		return fmt.Errorf("the library does not link against its own declarations: %w", err)
	}
	fmt.Printf("wrote %s and %s\n", tsvl, dtsv)
	if signKey != "" {
		id, err := compiler.SignLibrary(tsvl, signKey)
		if err != nil {
			return err
		}
		fmt.Printf("signed with key %s\n", id)
	}
	return nil
}

// cmdKeygen writes a private key and prints the public key for tsv.trustedKeys.
func cmdKeygen(args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: tsv keygen <name>   (writes <name>.key)")
	}
	path := args[0] + ".key"
	pub, err := compiler.GenerateKey(path)
	if err != nil {
		return err
	}
	fmt.Printf("wrote the private key %s (keep it secret, never commit it)\npublic key: %s\nkey id:     %s\nadd the public key to \"trustedKeys\" in the tsv.package.json of whoever uses your library\n", path, compiler.KeyString(pub), vm.KeyID(pub))
	return nil
}

func cmdDisasm(args []string) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("cannot disassemble %s: malformed image (%v)", strings.Join(args, " "), r)
		}
	}()
	if len(args) != 1 {
		return fmt.Errorf("usage: tsv disasm <file.tsv|file.tsvc|file.tsvl>")
	}
	if strings.HasSuffix(args[0], compiler.LibSuffix) {
		data, err := os.ReadFile(args[0])
		if err != nil {
			return err
		}
		lib, err := vm.UnmarshalLibrary(data)
		if err != nil {
			return fmt.Errorf("%s: %w", args[0], err)
		}
		fmt.Print(lib.Disassemble())
		return nil
	}
	var p *vm.Program
	if strings.HasSuffix(args[0], ".tsvc") {
		// Reading an image must work on one the verifier would refuse.
		var data []byte
		if data, err = os.ReadFile(args[0]); err == nil {
			p, err = vm.Unmarshal(data)
		}
		if err != nil && data != nil {
			err = fmt.Errorf("%s: %w", args[0], err)
		}
	} else {
		p, err = load(args[0])
	}
	if err != nil {
		return err
	}
	fmt.Print(p.Disassemble())
	return nil
}

// cmdDebug runs a program under the debugger: a DAP server on stdio or TCP, or
// the command line debugger with --repl.
func cmdDebug(args []string) error {
	const use = "usage: tsv debug [--port N | --repl] [--allow-...] [--virtual-clock] <file.tsv> [args...]"
	cfg := debugger.Config{}
	port, repl := "", false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if cfg.Path != "" {
			cfg.Args = append(cfg.Args, a)
			continue
		}
		if a == "--" {
			f, err := entrypointFile("debug")
			if err != nil {
				return err
			}
			cfg.Path, cfg.Args = f, append(cfg.Args, args[i+1:]...)
			break
		}
		if _, _, ok := vm.ParsePermissionFlag(a); ok || a == "--allow-all" {
			cfg.Perms = append(cfg.Perms, a)
			continue
		}
		switch a {
		case "--repl":
			repl = true
		case "--virtual-clock":
			cfg.VirtualClock = true
		case "--port":
			if i+1 >= len(args) {
				return errors.New("--port needs a number")
			}
			if n, err := strconv.Atoi(args[i+1]); err != nil || n < 0 || n > 65535 {
				return fmt.Errorf("--port needs a port number, got %q", args[i+1])
			}
			port = args[i+1]
			i++
		default:
			cfg.Path = a
		}
	}
	if cfg.Path == "" && (repl || port != "") {
		f, err := entrypointFile("debug")
		if err != nil {
			return fmt.Errorf("%w\n%s", err, use)
		}
		cfg.Path = f
	} else if cfg.Path == "" { // the DAP client names the program in its launch request; the entrypoint is the default
		if f, err := entrypointFile("debug"); err == nil {
			cfg.Path = f
		}
	}
	if cfg.Path != "" {
		if err := refuseProgramEntry(cfg.Path); err != nil {
			return err
		}
	}
	switch {
	case repl:
		if cfg.Path == "" {
			return errors.New(use)
		}
		return debugger.RunREPL(cfg, os.Stdin, os.Stdout)
	case port != "":
		return debugger.ListenAndServe("127.0.0.1:"+port, cfg, os.Stderr)
	}
	srv := debugger.NewServer(os.Stdin, os.Stdout)
	srv.Program, srv.Perms = cfg.Path, cfg.Perms
	return srv.Serve()
}
