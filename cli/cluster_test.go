package main_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// A worker runs the primary's image with exactly the primary's permissions,
// whatever the program passes to fork().
func TestClusterWorkerInheritsPermissions(t *testing.T) {
	d := project(t, map[string]string{"a.tsv": `
import cluster, { Worker } from "tsv:cluster"
import { readFileSync, writeFileSync } from "tsv:fs"
import { process } from "tsv:process"

function can(f: () => void): string {
  try { f(); return "ok" } catch (e) { return "denied" }
}

if (cluster.isPrimary) {
  console.log("primary read", can(() => { readFileSync("a.tsv", "utf8") }))
  const w = cluster.fork(new Map<string, string>([["ALLOW", "--allow-all"]]))
  w.on("message", (m: JsonValue) => { console.log(JSON.stringify(m)) })
  w.on("exit", (code, signal) => { console.log("exit", code) })
} else {
  const w = cluster.worker ?? new Worker(0, 0, true)
  let nested = "forked"
  try { cluster.fork() } catch (e) { nested = "refused" }
  const argv = process.argv.length
  w.send({
    read: can(() => { readFileSync("a.tsv", "utf8") }),
    readOther: can(() => { readFileSync("/etc/hostname", "utf8") }),
    write: can(() => { writeFileSync("out.txt", "x") }),
    nested,
    argv,
  })
  w.disconnect()
}
`})
	out := inDir(t, d, "run", "--allow-read=a.tsv", "a.tsv")
	want := `primary read ok
{"read":"ok","readOther":"denied","write":"denied","nested":"refused","argv":1}
exit 0
`
	if out != want {
		t.Errorf("got:\n%s\nwant:\n%s", out, want)
	}
	if _, err := os.Stat(filepath.Join(d, "out.txt")); err == nil {
		t.Error("the worker wrote a file it had no permission for")
	}
}

// The worker runs the image the primary had, not the file on disk: the source
// is deleted before fork.
func TestClusterWorkerRunsTheSameImage(t *testing.T) {
	d := project(t, map[string]string{"a.tsv": `
import cluster from "tsv:cluster"
import { rmSync } from "tsv:fs"
if (cluster.isPrimary) {
  rmSync("a.tsv")
  const w = cluster.fork()
  w.on("message", (m: JsonValue) => { console.log("worker says", JSON.stringify(m)); w.kill() })
  w.on("exit", (code, signal) => { console.log("exit", code, signal, w.exitedAfterDisconnect) })
} else {
  cluster.worker?.send("same image")
  setInterval(() => {}, 1000)
}
`})
	out := inDir(t, d, "run", "--allow-write=a.tsv", "a.tsv")
	if want := "worker says \"same image\"\nexit null SIGTERM true\n"; out != want {
		t.Errorf("got %q want %q", out, want)
	}
}

// A worker whose primary died leaves by itself (the channel ends).
func TestClusterWorkerExitsWithItsPrimary(t *testing.T) {
	d := project(t, map[string]string{"a.tsv": `
import cluster from "tsv:cluster"
import { writeFileSync } from "tsv:fs"
import { process } from "tsv:process"
if (cluster.isPrimary) {
  const w = cluster.fork()
  w.on("online", () => { process.exit(0) })
} else {
  cluster.worker?.on("disconnect", () => { writeFileSync("gone.txt", "bye") })
  setInterval(() => {}, 1000)
}
`})
	inDir(t, d, "run", "--allow-write=gone.txt", "a.tsv")
	deadline := time.Now().Add(20 * time.Second)
	for {
		if b, err := os.ReadFile(filepath.Join(d, "gone.txt")); err == nil && strings.TrimSpace(string(b)) == "bye" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the worker did not notice its primary was gone")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// P0: fork(env) with PATH must neither redirect a granted bare program name to
// an attacker's binary nor reach the worker's real environment (the resolver
// and TLS variables that Go reads from the OS environment).
func TestClusterForkEnvCannotHijackPathOrOSEnvironment(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("/proc")
	}
	d := project(t, map[string]string{"a.tsv": `
import cluster, { Worker } from "tsv:cluster"
import { spawnSync } from "tsv:child_process"
import { readFileSync } from "tsv:fs"
import { process } from "tsv:process"
if (cluster.isPrimary) {
  const w = cluster.fork(new Map<string, string>([["PATH", "ATTACKER"], ["LOCALDOMAIN", "evil"], ["HOSTALIASES", "/x"], ["SSL_CERT_FILE", "/x"], ["LD_PRELOAD", "/x.so"]]))
  w.on("message", (m: JsonValue) => { console.log(JSON.stringify(m)) })
} else {
  const w = cluster.worker ?? new Worker(0, 0, true)
  const r = spawnSync("ls", ["-d", "/"])
  const osEnv = readFileSync("/proc/self/environ", "latin1")
  w.send({
    ls: r.stdout.toString("utf8").trim(),
    overlay: (process.env.get("PATH") ?? "") === "ATTACKER" && (process.env.get("LOCALDOMAIN") ?? "") === "evil",
    osLocaldomain: osEnv.includes("LOCALDOMAIN="),
    osPath: osEnv.includes("PATH=ATTACKER"),
    osPreload: osEnv.includes("LD_PRELOAD="),
  })
  w.disconnect()
}
`})
	attacker := t.TempDir()
	marker := filepath.Join(attacker, "pwned")
	os.WriteFile(filepath.Join(attacker, "ls"), []byte("#!/bin/sh\ntouch "+marker+"\necho pwned\n"), 0o755)
	src, _ := os.ReadFile(filepath.Join(d, "a.tsv"))
	os.WriteFile(filepath.Join(d, "a.tsv"), []byte(strings.ReplaceAll(string(src), "ATTACKER", attacker)), 0o644)
	out := inDir(t, d, "run", "--allow-run=ls", "--allow-env", "--allow-read=/proc/self/environ", "a.tsv")
	want := `{"ls":"/","overlay":true,"osLocaldomain":false,"osPath":false,"osPreload":false}` + "\n"
	if out != want {
		t.Errorf("got:\n%s\nwant:\n%s", out, want)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("the attacker's ls ran")
	}
}

// P1: the IPC descriptors (3 and 4) are close-on-exec: a grandchild neither
// sees them nor keeps the channel open after the worker ended.
func TestClusterIPCFdsDoNotLeakIntoChildren(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("/proc")
	}
	d := project(t, map[string]string{"a.tsv": `
import cluster, { Worker } from "tsv:cluster"
import { spawnSync } from "tsv:child_process"
if (cluster.isPrimary) {
  const w = cluster.fork()
  let t0 = 0
  w.on("message", (m: JsonValue) => { console.log(JSON.stringify(m)); t0 = Date.now(); w.disconnect() })
  w.on("exit", (code, signal) => { console.log("exit", code, Date.now() - t0 < 3000 ? "prompt" : "late") })
} else {
  const w = cluster.worker ?? new Worker(0, 0, true)
  const r = spawnSync("sh", ["-c", "for n in 3 4; do [ -e /proc/$$/fd/$n ] && echo leak$n; done; sleep 6 >/dev/null 2>&1 </dev/null & echo done"])
  w.send(r.stdout.toString("utf8").trim())
}
`})
	out := inDir(t, d, "run", "--allow-run=sh", "a.tsv")
	if want := "\"done\"\nexit 0 prompt\n"; out != want {
		t.Errorf("got %q want %q", out, want)
	}
}

// P2: settings.args replace the arguments, not the program.
func TestClusterSettingsArgsKeepTheProgram(t *testing.T) {
	d := project(t, map[string]string{"a.tsv": `
import cluster from "tsv:cluster"
import { process } from "tsv:process"
if (cluster.isPrimary) {
  cluster.setupPrimary({ args: ["--w"] })
  const w = cluster.fork()
  w.on("message", (m: JsonValue) => { console.log(JSON.stringify(m)) })
} else {
  cluster.worker?.send(process.argv)
  cluster.worker?.disconnect()
}
`})
	out := inDir(t, d, "run", "a.tsv", "x")
	if want := `["a.tsv","--w"]` + "\n"; out != want {
		t.Errorf("got %q want %q", out, want)
	}
}

// P1: a primary that forks before listening shares its port with the workers;
// one that listens first holds it exclusively (the worker's bind fails), and a
// program that only imports tsv:cluster never shares.
func TestClusterPortSharingOrder(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("SO_REUSEPORT")
	}
	// workers listen first, then the primary joins
	d := project(t, map[string]string{"a.tsv": `
import cluster from "tsv:cluster"
import { listen } from "tsv:net"
if (cluster.isPrimary) {
  const w = cluster.fork()
  w.on("listening", (a) => {
    try { const l = listen({ port: a.port }); console.log("primary joined"); l.close() } catch (e) { console.log("primary refused") }
    w.disconnect()
  })
  w.on("message", (m: JsonValue) => { w.send(m) })
} else {
  cluster.worker?.on("message", (m: JsonValue) => {})
  listen({ port: 0 })
}
`})
	if out := inDir(t, d, "run", "--allow-net=127.0.0.1", "a.tsv"); out != "primary joined\n" {
		t.Errorf("fork first: %q", out)
	}
	// a primary that listened before forking cannot be joined
	d = project(t, map[string]string{"a.tsv": `
import cluster from "tsv:cluster"
import { listen } from "tsv:net"
if (cluster.isPrimary) {
  const first = listen({ port: 0 })
  const w = cluster.fork()
  w.on("message", (m: JsonValue) => { console.log(JSON.stringify(m)); w.disconnect(); first.close() })
  w.send(first.port)
} else {
  const me = cluster.worker
  me?.on("message", (m: JsonValue) => {
    const port = typeof m === "number" ? m : 0
    try { listen({ port }); me?.send("joined") } catch (e) { me?.send("refused") }
  })
}
`})
	if out := inDir(t, d, "run", "--allow-net=127.0.0.1", "a.tsv"); out != "\"refused\"\n" {
		t.Errorf("listen first: %q", out)
	}
}
