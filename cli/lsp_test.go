package main_test

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestLSPOverStdio drives the real `tsv lsp` binary: the framing, the lifecycle
// and an exit code, as an editor would.
func TestLSPOverStdio(t *testing.T) {
	cmd := exec.Command(tsvBinary, "lsp")
	in, _ := cmd.StdinPipe()
	outPipe, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	out := bufio.NewReader(outPipe)
	send := func(v map[string]any) {
		v["jsonrpc"] = "2.0"
		data, _ := json.Marshal(v)
		fmt.Fprintf(in, "Content-Length: %d\r\n\r\n%s", len(data), data)
	}
	read := func() map[string]json.RawMessage {
		length := 0
		for {
			line, err := out.ReadString('\n')
			if err != nil {
				t.Fatalf("server output ended: %v", err)
			}
			line = strings.TrimSpace(line)
			if line == "" {
				break
			}
			fmt.Sscanf(line, "Content-Length: %d", &length)
		}
		buf := make([]byte, length)
		if _, err := io.ReadFull(out, buf); err != nil {
			t.Fatal(err)
		}
		var m map[string]json.RawMessage
		if err := json.Unmarshal(buf, &m); err != nil {
			t.Fatalf("not JSON: %q", buf)
		}
		return m
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	defer cmd.Process.Kill()

	uri := "file://" + filepath.ToSlash(filepath.Join(t.TempDir(), "p.tsv"))
	send(map[string]any{"id": 1, "method": "initialize", "params": map[string]any{"capabilities": map[string]any{}}})
	if r := read(); !strings.Contains(string(r["result"]), "hoverProvider") {
		t.Fatalf("initialize: %s", r["result"])
	}
	send(map[string]any{"method": "initialized", "params": map[string]any{}})
	send(map[string]any{"method": "textDocument/didOpen", "params": map[string]any{"textDocument": map[string]any{
		"uri": uri, "version": 1, "text": "let n: number = \"x\"\n"}}})
	d := read()
	if string(d["method"]) != `"textDocument/publishDiagnostics"` || !strings.Contains(string(d["params"]), "cannot assign a value of type string") {
		t.Fatalf("diagnostics: %s", d["params"])
	}
	send(map[string]any{"method": "textDocument/didChange", "params": map[string]any{
		"textDocument": map[string]any{"uri": uri, "version": 2}, "contentChanges": []map[string]any{{"text": "let n: number = 1\nlet m = n\n"}}}})
	if d := read(); !strings.Contains(string(d["params"]), `"diagnostics":[]`) {
		t.Fatalf("not cleared: %s", d["params"])
	}
	send(map[string]any{"id": 2, "method": "textDocument/hover", "params": map[string]any{
		"textDocument": map[string]any{"uri": uri}, "position": map[string]any{"line": 1, "character": 4}}})
	if r := read(); !strings.Contains(string(r["result"]), "let m: number") {
		t.Errorf("hover: %s", r["result"])
	}
	send(map[string]any{"id": 3, "method": "shutdown"})
	read()
	send(map[string]any{"method": "exit"})
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("tsv lsp exited with %v after shutdown", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("tsv lsp did not exit")
	}
}

func TestREPLOverPipe(t *testing.T) {
	cmd := exec.Command(tsvBinary, "repl")
	cmd.Dir = t.TempDir()
	cmd.Stdin = strings.NewReader("let a = 2\nconsole.log(\"side\")\na * 21\nlet a = 3\n.exit\n")
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("%v\n%s", err, stderr.String())
	}
	if stdout.String() != "side\n42\n" || !strings.Contains(stderr.String(), "<repl>:1:5: ") {
		t.Errorf("stdout %q stderr %q", stdout.String(), stderr.String())
	}
}

func TestREPLPermissionFlags(t *testing.T) {
	prog := "import { existsSync } from \"tsv:fs\"\nexistsSync(\"/\")\n"
	run := func(args ...string) (string, string) {
		cmd := exec.Command(tsvBinary, append([]string{"repl"}, args...)...)
		cmd.Dir = t.TempDir()
		cmd.Stdin = strings.NewReader(prog)
		var o, e strings.Builder
		cmd.Stdout, cmd.Stderr = &o, &e
		cmd.Run()
		return o.String(), e.String()
	}
	if o, e := run(); o != "" || !strings.Contains(e, "denied") {
		t.Errorf("without a flag: %q %q", o, e)
	}
	if o, _ := run("--allow-read"); o != "true\n" {
		t.Errorf("--allow-read: %q", o)
	}
	if _, e := run("--bogus"); e == "" {
		t.Error("unknown flag accepted")
	}
}

func TestREPLExitCode(t *testing.T) {
	cmd := exec.Command(tsvBinary, "repl")
	cmd.Dir = t.TempDir()
	cmd.Stdin = strings.NewReader("process.exit(3)\n")
	err := cmd.Run()
	if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != 3 {
		t.Errorf("got %v, want exit status 3", err)
	}
}
