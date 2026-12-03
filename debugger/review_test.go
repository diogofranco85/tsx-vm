package debugger

import (
	"bufio"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// write adds a file next to the program written by program().
func write(t *testing.T, dir, name, src string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func (c *client) evalAt(frame any, expr string) (string, string) {
	c.t.Helper()
	seq := c.send("evaluate", map[string]any{"expression": expr, "frameId": frame})
	for {
		m := c.next()
		if m["type"] == "event" {
			c.events = append(c.events, m)
			continue
		}
		if int(m["request_seq"].(float64)) == seq {
			if m["success"] == true {
				return m["body"].(map[string]any)["result"].(string), ""
			}
			return "", m["message"].(string)
		}
	}
}

func TestDAPEvaluateThatNeverFinishesIsBounded(t *testing.T) {
	path := program(t, `class C { spin(): number { while (true) {} return 1 } }
const c = new C()
console.log(1)
`)
	c := newClient(t, path)
	c.breakAt(path, 3)
	c.start()
	c.waitEvent("stopped")
	id := c.stackTop(1)["id"]
	for _, e := range []string{"c.spin()", "(() => { while (true) {} return 1 })()"} {
		if _, msg := c.evalAt(id, e); !strings.Contains(msg, "evaluation did not finish within") {
			t.Errorf("%s: %q", e, msg)
		}
	}
	if got, msg := c.evalAt(id, "1 + 1"); got != "2" {
		t.Errorf("session did not survive: %q %q", got, msg)
	}
	c.request("continue", map[string]any{"threadId": 1})
	c.waitEvent("terminated")
}

func TestDAPLoopingConditionStopsAndReports(t *testing.T) {
	path := program(t, "let x = 1\nconsole.log(x)\n")
	c := newClient(t, path)
	c.request("setBreakpoints", map[string]any{"source": map[string]any{"path": path},
		"breakpoints": []map[string]any{{"line": 2, "condition": "(() => { while (true) {} return true })()"}}})
	c.start()
	c.waitEvent("stopped")
	if out := c.outputText(); !strings.Contains(out, "did not finish within") {
		t.Errorf("no error shown for the condition: %q", out)
	}
	c.request("continue", map[string]any{"threadId": 1})
	c.waitEvent("terminated")
}

func TestDAPEvaluateUsesTheFramesOwnModule(t *testing.T) {
	dir := t.TempDir()
	main := write(t, dir, "main.tsv", "import { useHidden } from \"./lib.tsv\"\nclass Hidden { h: number = 5 }\nconst mine = new Hidden()\nconsole.log(useHidden(), mine.h)\n")
	lib := write(t, dir, "lib.tsv", "class Hidden { h: string = \"text\" }\nexport function useHidden(): number {\n  const hid = new Hidden()\n  return hid.h.length\n}\n")
	c := newClient(t, main)
	c.breakAt(lib, 4)
	c.start()
	c.waitEvent("stopped")
	id := c.stackTop(1)["id"]
	if got, msg := c.evalAt(id, "hid.h"); got != "'text'" {
		t.Errorf("hid.h = %q %q", got, msg)
	}
	// Typed against lib's class, so the checker refuses what would have read
	// a string as a number.
	if _, msg := c.evalAt(id, "hid.h + 1"); !strings.Contains(msg, "<expr>:1:") || strings.Contains(msg, "internal") {
		t.Errorf("hid.h + 1: %q", msg)
	}
	c.request("continue", map[string]any{"threadId": 1})
	c.waitEvent("terminated")
}

func TestDAPEvaluatePrivateClassOfAnotherModule(t *testing.T) {
	dir := t.TempDir()
	main := write(t, dir, "main.tsv", "import { useHidden } from \"./lib2.tsv\"\nconsole.log(useHidden())\n")
	lib := write(t, dir, "lib2.tsv", "class Hidden { h: number = 5 }\nexport function useHidden(): number {\n  const hid = new Hidden()\n  return hid.h\n}\n")
	c := newClient(t, main)
	c.breakAt(lib, 4)
	c.start()
	c.waitEvent("stopped")
	if got, msg := c.evalAt(c.stackTop(1)["id"], "hid.h + 1"); got != "6" {
		t.Errorf("hid.h + 1 = %q %q", got, msg)
	}
	c.request("continue", map[string]any{"threadId": 1})
	c.waitEvent("terminated")
}

func TestDAPEvaluateErrors(t *testing.T) {
	path := program(t, "const f = (x: number): number => x + 1\nconst p: Promise<number> = Promise.resolve(3)\nasync function af(): Promise<number> { return 1 }\nconsole.log(f(1))\n")
	c := newClient(t, path)
	c.breakAt(path, 4)
	c.start()
	c.waitEvent("stopped")
	id := c.stackTop(1)["id"]
	for expr, want := range map[string]string{
		"f(1)":  "cannot be evaluated",
		"p":     "cannot be evaluated",
		"af()":  "cannot be evaluated",
		"1 +":   "<expr>:1:4:",
		"1 + 1": "",
	} {
		if got, msg := c.evalAt(id, expr); want == "" && got != "2" || want != "" && !strings.Contains(msg, want) {
			t.Errorf("%q: %q %q, want %q", expr, got, msg, want)
		}
	}
	c.request("continue", map[string]any{"threadId": 1})
	c.waitEvent("terminated")
}

// raw serves a server over pipes and returns the bytes to feed and what it
// answers.
func raw(t *testing.T) (io.WriteCloser, *bufio.Reader, chan error) {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := NewServer(inR, outW).Serve()
		outW.Close()
		done <- err
	}()
	t.Cleanup(func() { inW.Close() })
	return inW, bufio.NewReader(outR), done
}

func TestDAPInitializeAdvertisesExceptionFilters(t *testing.T) {
	c := &client{t: t}
	in, out, _ := raw(t)
	c.in, c.out = in, out
	c.pump()
	body := c.request("initialize", map[string]any{"adapterID": "tsv"})
	fs, ok := body["exceptionBreakpointFilters"].([]any)
	if !ok || len(fs) != 2 {
		t.Fatalf("filters = %v", body["exceptionBreakpointFilters"])
	}
	for i, want := range []string{"all", "uncaught"} {
		f := fs[i].(map[string]any)
		if f["filter"] != want || f["label"] == "" {
			t.Errorf("filter %d = %v", i, f)
		}
	}
	if fs[1].(map[string]any)["default"] != true || fs[0].(map[string]any)["default"] != false {
		t.Errorf("defaults = %v", fs)
	}
}

func TestDAPBadFraming(t *testing.T) {
	in, _, done := raw(t)
	go io.WriteString(in, "Content-Length: 99999999999\r\n\r\n")
	if err := <-done; err == nil || !strings.Contains(err.Error(), "limit") {
		t.Errorf("huge length: %v", err)
	}
	in, _, done = raw(t)
	go io.WriteString(in, "Content-Length: abc\r\n\r\n")
	if err := <-done; err == nil {
		t.Error("malformed length accepted")
	}
}

func TestDAPMalformedJSONKeepsTheSession(t *testing.T) {
	c := &client{t: t}
	in, out, _ := raw(t)
	c.in, c.out = in, out
	c.pump()
	io.WriteString(in, "Content-Length: 5\r\n\r\n{abc}")
	if msg := c.next(); msg["type"] == nil {
		t.Fatal(msg)
	}
	if msg := c.fail("threads", nil); !strings.Contains(msg, "launch") {
		t.Errorf("session lost: %q", msg)
	}
}

func TestDAPHitConditionAndExit(t *testing.T) {
	path := program(t, "let x = 1\nconsole.log(x)\n")
	c := newClient(t, path)
	body := c.request("setBreakpoints", map[string]any{"source": map[string]any{"path": path},
		"breakpoints": []map[string]any{{"line": 2, "hitCondition": "abc"}}})
	bp := body["breakpoints"].([]any)[0].(map[string]any)
	if bp["verified"] != false || !strings.Contains(bp["message"].(string), "hitCondition") {
		t.Errorf("bp = %v", bp)
	}
	c.start()
	c.waitEvent("stopped") // an invalid hitCondition is reported, and the line still stops
	c.request("continue", map[string]any{"threadId": 1})
	c.waitEvent("terminated")
	if msg := c.fail("threads", nil); !strings.Contains(msg, "exited") {
		t.Errorf("threads after exit: %q", msg)
	}
	if msg := c.fail("stackTrace", map[string]any{"threadId": 1}); !strings.Contains(msg, "exited") {
		t.Errorf("stackTrace after exit: %q", msg)
	}
}

func TestDAPPauseLandsInAnAsyncLoop(t *testing.T) {
	path := program(t, "async function f(): Promise<void> {\n  let i = 0\n  while (true) { i = i + 1; await Promise.resolve(0) }\n}\nf()\n")
	c := newClient(t, path)
	c.start()
	for {
		c.request("pause", map[string]any{"threadId": 1})
		if b := c.waitEvent("stopped"); b["reason"] == "pause" {
			break
		}
	}
	c.request("disconnect", nil)
}
