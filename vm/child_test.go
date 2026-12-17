package vm_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/diogofranco85/tsx-vm/vm"
)

func linuxOnly(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("needs the Linux userland")
	}
}

func TestCheckRun(t *testing.T) {
	linuxOnly(t)
	bin := t.TempDir()
	tool := filepath.Join(bin, "mytool")
	os.WriteFile(tool, []byte("#!/bin/sh\n"), 0o755)
	os.Symlink("/usr/bin/ls", filepath.Join(bin, "ls2"))
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	h := func(scopes ...string) *vm.Host {
		return &vm.Host{Perms: vm.Permissions{Run: scopes}, Manifest: "tsv.package.json"}
	}
	cases := []struct {
		name   string
		scopes []string
		file   string
		ok     bool
	}{
		{"nothing granted", nil, "echo", false},
		{"whole kind", []string{""}, "anything", true},
		{"name as given", []string{"echo"}, "echo", true},
		{"other name", []string{"echo"}, "cat", false},
		{"name granted, path used", []string{"echo"}, "/usr/bin/echo", true},
		{"name granted, merged-usr path", []string{"echo"}, "/bin/echo", true},
		{"path granted, name used", []string{"/usr/bin/echo"}, "echo", true},
		{"path granted, other path", []string{"/usr/bin/echo"}, "/usr/bin/cat", false},
		{"name from PATH, path used", []string{"mytool"}, tool, true},
		{"symlink is not its target", []string{"ls"}, filepath.Join(bin, "ls2"), false},
		{"symlink name is not its target", []string{"ls2"}, "ls", false},
		{"a name is not a path suffix", []string{"echo"}, "./echo", false},
		{"unknown name granted", []string{"nope"}, "nope", true},
	}
	for _, c := range cases {
		if err := h(c.scopes...).CheckRun(c.file, ""); (err == nil) != c.ok {
			t.Errorf("%s: scopes %v file %q: %v", c.name, c.scopes, c.file, err)
		}
	}
	if err := h().CheckRun("git", ""); err == nil || err.Error() != `run access to "git" denied; run with --allow-run=git or add it to permissions.run in tsv.package.json` {
		t.Errorf("message: %v", err)
	}
	if err := (&vm.Host{Perms: vm.AllowAll()}).CheckRun("git", ""); err != nil {
		t.Errorf("all: %v", err)
	}
	// A path with a slash is relative to the child's cwd, so the same text is another program elsewhere.
	other := t.TempDir()
	os.WriteFile(filepath.Join(other, "x"), []byte("#!/bin/sh\n"), 0o755)
	g := &vm.Host{Perms: vm.Permissions{Run: []string{filepath.Join(other, "x")}}}
	if err := g.CheckRun("./x", other); err != nil {
		t.Errorf("relative to cwd: %v", err)
	}
	if err := g.CheckRun("./x", bin); err == nil {
		t.Error("relative to another cwd must not match")
	}
}

func TestNativePermissionRun(t *testing.T) {
	if vm.NativePermission("Child.spawn") != "run" || vm.NativePermission("Child.runSync") != "run" || vm.NativePermission("Child.read") != "" {
		t.Error("child natives")
	}
}

func runAll(t *testing.T, src string, run ...string) string {
	t.Helper()
	got, err := runHost(t, src, &vm.Host{Perms: vm.Permissions{Run: run}})
	if err != nil {
		t.Fatalf("%v\noutput: %s", err, got)
	}
	return got
}

func TestChildSpawnEventsAndOutput(t *testing.T) {
	linuxOnly(t)
	got := runAll(t, `
import { spawn } from "tsv:child_process"
async function main(): Promise<void> {
  const c = spawn("echo", ["hi", "there"])
  console.log(c.pid !== null, c.exitCode, c.spawnfile)
  c.on("spawn", () => { console.log("spawn") })
  c.stdout?.on("data", (d: Buffer) => { console.log("data", JSON.stringify(d.toString())) })
  const late: string[] = []
  c.stdout?.on("end", () => { late.push("end") })
  c.on("exit", (code, sig) => { late.push("exit " + String(code ?? -1) + " " + (sig ?? "none")) })
  await new Promise<void>((resolve) => { c.on("close", (code, sig) => { console.log("close", code, sig); resolve() }) })
  console.log(late.sort().join(","), c.exitCode, c.signalCode, c.killed)
}
main()
`, "echo")
	want := "true null echo\nspawn\ndata \"hi there\\n\"\nclose 0 null\nend,exit 0 none 0 null false\n"
	if got != want {
		t.Errorf("got %q\nwant %q", got, want)
	}
}

func TestChildExitCodeStdinAndShell(t *testing.T) {
	linuxOnly(t)
	got := runAll(t, `
import { spawn } from "tsv:child_process"
async function done(c: ChildProcess): Promise<number | null> {
  return await new Promise<number | null>((resolve) => { c.on("close", (code, sig) => { resolve(code) }) })
}
async function main(): Promise<void> {
  const sh = spawn("sh", ["-c", "echo oops >&2; exit 3"])
  sh.stderr?.on("data", (d: Buffer) => { console.log("stderr", d.toString().trim()) })
  console.log("code", await done(sh))
  const cat = spawn("cat")
  cat.stdin?.write("one ")
  cat.stdin?.end("two")
  let text = ""
  cat.stdout?.on("data", (d: Buffer) => { text += d.toString() })
  await done(cat)
  console.log("cat", text)
  const s = spawn("echo $((6*7))", [], { shell: true })
  let n = ""
  s.stdout?.on("data", (d: Buffer) => { n += d.toString() })
  await done(s)
  console.log("shell", n.trim())
  const e = new Map<string, string>()
  e.set("GREETING", "hello")
  const w = spawn("sh", ["-c", "echo $GREETING; pwd"], { env: e, cwd: "/tmp" })
  let o = ""
  w.stdout?.on("data", (d: Buffer) => { o += d.toString() })
  await done(w)
  console.log(JSON.stringify(o))
}
import { ChildProcess } from "tsv:child_process"
main()
`, "echo", "sh", "cat", "/bin/sh")
	want := "stderr oops\ncode 3\ncat one two\nshell 42\n\"hello\\n/tmp\\n\"\n"
	if got != want {
		t.Errorf("got %q\nwant %q", got, want)
	}
}

func TestChildKillENOENTAndAsyncIteration(t *testing.T) {
	linuxOnly(t)
	got := runAll(t, `
import { spawn } from "tsv:child_process"
async function main(): Promise<void> {
  const sl = spawn("sleep", ["60"])
  await new Promise<void>((resolve) => { sl.on("spawn", () => { resolve() }) })
  console.log("kill", sl.kill("SIGKILL"))
  await new Promise<void>((resolve) => { sl.on("exit", (c, s) => { console.log("exit", c, s, sl.killed, sl.signalCode); resolve() }) })
  console.log("again", sl.kill())
  try { sl.kill("SIGNOPE") } catch (e) { console.log(e.message) }

  const bad = spawn("tsv-no-such-program")
  console.log(bad.pid)
  await new Promise<void>((resolve) => {
    bad.on("error", (e) => { console.log(e.message) })
    bad.on("close", (c, s) => { console.log("close", c); resolve() })
  })
  const echo = spawn("echo", ["iter"])
  const so = echo.stdout
  if (so !== null) { for await (const c of so) { console.log("chunk", c.toString().trim()) } }
}
main()
`, "sleep", "tsv-no-such-program", "echo")
	want := "kill true\nexit null SIGKILL true SIGKILL\nagain false\nUnknown signal: SIGNOPE\nnull\nspawn tsv-no-such-program ENOENT\nclose -2\nchunk iter\n"
	if got != want {
		t.Errorf("got %q\nwant %q", got, want)
	}
}

func TestChildExecAndFile(t *testing.T) {
	linuxOnly(t)
	got := runAll(t, `
import { exec, execFile } from "tsv:child_process"
async function viaExec(cmd: string, maxBuffer: number): Promise<string> {
  return await new Promise<string>((resolve) => {
    exec(cmd, { maxBuffer: maxBuffer }, (err, out, errout) => {
      resolve(JSON.stringify([err === null ? "ok" : err.code, out.length > 20 ? String(out.length) : out, errout]))
    })
  })
}
async function main(): Promise<void> {
  console.log(await viaExec("echo out; echo err >&2", 1000))
  console.log(await viaExec("exit 5", 1000))
  console.log(await viaExec("yes | head -c 5000", 1000))
  await new Promise<void>((resolve) => {
    execFile("echo", ["a", "b"], (err, out, errout) => { console.log("file", err, JSON.stringify(out)); resolve() })
  })
  await new Promise<void>((resolve) => {
    execFile("tsv-no-such-program", (err, out, errout) => { console.log("missing", err?.code, err?.message); resolve() })
  })
}
main()
`, "/bin/sh", "echo", "tsv-no-such-program")
	want := "[\"ok\",\"out\\n\",\"err\\n\"]\n[5,\"\",\"\"]\n[\"ERR_CHILD_PROCESS_STDIO_MAXBUFFER\",\"1000\",\"\"]\nfile null \"a b\\n\"\nmissing ENOENT spawn tsv-no-such-program ENOENT\n"
	if got != want {
		t.Errorf("got %q\nwant %q", got, want)
	}
}

func TestChildSync(t *testing.T) {
	linuxOnly(t)
	got := runAll(t, `
import { execSync, execFileSync, spawnSync, ExecError } from "tsv:child_process"
console.log(execSync("echo sync").toString().trim(), execFileSync("echo", ["x", "y"]).toString().trim())
try { execSync("echo out; echo bad >&2; exit 2", { stdio: "pipe" }) } catch (e) {
  if (e instanceof ExecError) { console.log(e.name, e.status, e.code, JSON.stringify(e.stdout), JSON.stringify(e.stderr), e.message) }
}
const r = spawnSync("cat", [], { input: "xyz" })
console.log(r.status, r.signal, r.stdout.toString(), r.error === null, r.pid > 0)
const t = spawnSync("sleep", ["60"], { timeout: 50 })
console.log(t.status, t.signal, t.error?.code)
const b = spawnSync("sh", ["-c", "yes | head -c 5000"], { maxBuffer: 100 })
console.log(b.error?.code, b.stdout.length)
const n = spawnSync("tsv-no-such-program", ["a"])
console.log(n.status, n.pid, n.error?.code, n.error?.errno, n.error?.syscall, n.error?.spawnargs)
try { execFileSync("tsv-no-such-program") } catch (e) { if (e instanceof ExecError) { console.log(e.code, e.message) } }
`, "echo", "sh", "cat", "sleep", "tsv-no-such-program", "/bin/sh")
	want := "sync x y\nExecError 2 2 \"out\\n\" \"bad\\n\" Command failed: echo out; echo bad >&2; exit 2\nbad\n\n" +
		"0 null xyz true true\nnull SIGTERM ETIMEDOUT\nENOBUFS 100\nnull 0 ENOENT -2 spawnSync tsv-no-such-program [ 'a' ]\nENOENT spawnSync tsv-no-such-program ENOENT\n"
	if got != want {
		t.Errorf("got %q\nwant %q", got, want)
	}
}

func TestChildInheritGoesThroughTheProgramOutput(t *testing.T) {
	linuxOnly(t)
	got := runAll(t, `
import { spawn, spawnSync } from "tsv:child_process"
async function main(): Promise<void> {
  console.log("before")
  const c = spawn("echo", ["from child"], { stdio: "inherit" })
  console.log(c.stdout)
  await new Promise<void>((resolve) => { c.on("close", (code, sig) => { resolve() }) })
  console.log("between")
  spawnSync("echo", ["sync child"], { stdio: "inherit" })
  console.log("after")
}
main()
`, "echo")
	if want := "before\nnull\nfrom child\nbetween\nsync child\nafter\n"; got != want {
		t.Errorf("got %q\nwant %q", got, want)
	}
}

func TestChildDeniedAndScoped(t *testing.T) {
	linuxOnly(t)
	src := `
import { spawn, execSync, spawnSync } from "tsv:child_process"
try { spawn("echo", ["a"]) } catch (e) { console.log(e.name, e.message) }
try { execSync("echo a") } catch (e) { console.log(e.name, e.message) }
try { spawnSync("echo", ["a"], { shell: true }) } catch (e) { console.log(e.name, e.message) }
`
	got, err := runHost(t, src, &vm.Host{Perms: vm.Permissions{Run: []string{"echo"}}, Manifest: "tsv.package.json"})
	deny := func(p string) string {
		return "PermissionDenied run access to \"" + p + "\" denied; run with --allow-run=" + p + " or add it to permissions.run in tsv.package.json\n"
	}
	// echo is granted; the shell is not, so shell: true and exec() are denied.
	if err != nil || got != deny("/bin/sh")+deny("/bin/sh") {
		t.Errorf("scoped: err %v got %q", err, got)
	}
	got, err = runHost(t, src, &vm.Host{})
	if err != nil || !strings.HasPrefix(got, "PermissionDenied run access to \"echo\" denied; run with --allow-run=echo\n") {
		t.Errorf("default deny: err %v got %q", err, got)
	}
	if got, err = runHost(t, src, &vm.Host{Perms: vm.AllowAll()}); err != nil || got != "" {
		t.Errorf("all: err %v got %q", err, got)
	}
}

func TestChildKeepsTheLoopAliveWithoutDeadlock(t *testing.T) {
	linuxOnly(t)
	got := runAll(t, `
import { spawn } from "tsv:child_process"
const c = spawn("sh", ["-c", "sleep 0.2; exit 7"])
c.on("exit", (code, sig) => { console.log("exit", code) })
`, "sh")
	if got != "exit 7\n" {
		t.Errorf("got %q", got)
	}
}
