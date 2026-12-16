package main_test

import (
	"os"
	"path/filepath"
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
  for (const bad of ["LD_PRELOAD", "TSV_VERIFY", "GODEBUG"]) {
    try { cluster.fork(new Map<string, string>([[bad, "1"]])); console.log("forked with", bad) } catch (e) { console.log("refused", bad) }
  }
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
	want := `refused LD_PRELOAD
refused TSV_VERIFY
refused GODEBUG
primary read ok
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
