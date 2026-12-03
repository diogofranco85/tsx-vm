package debugger

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// client drives a Server over pipes with scripted JSON, like an editor.
type client struct {
	t      *testing.T
	in     io.WriteCloser
	out    *bufio.Reader
	seq    int
	events []map[string]any
	served chan error
	msgs   chan map[string]any
}

const guard = 20 * time.Second // a hang fails the test; nothing waits on it otherwise

func newClient(t *testing.T, program string) *client {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	srv := NewServer(inR, outW)
	c := &client{t: t, in: inW, out: bufio.NewReader(outR), served: make(chan error, 1)}
	go func() {
		err := srv.Serve()
		outW.Close()
		c.served <- err
	}()
	t.Cleanup(func() { inW.Close() })
	c.pump()
	c.request("initialize", map[string]any{"adapterID": "tsv"})
	c.request("launch", map[string]any{"program": program, "virtualClock": true})
	return c
}

func (c *client) send(command string, args any) int {
	c.seq++
	body, _ := json.Marshal(map[string]any{"seq": c.seq, "type": "request", "command": command, "arguments": args})
	fmt.Fprintf(c.in, "Content-Length: %d\r\n\r\n%s", len(body), body)
	return c.seq
}

// pump reads messages for the whole life of the connection, so the server
// never blocks writing an event while the client is sending.
func (c *client) pump() {
	c.msgs = make(chan map[string]any, 256)
	go func() {
		defer close(c.msgs)
		for {
			length := -1
			for {
				line, err := c.out.ReadString('\n')
				if err != nil {
					return
				}
				line = strings.TrimRight(line, "\r\n")
				if line == "" {
					break
				}
				fmt.Sscanf(line, "Content-Length: %d", &length)
			}
			buf := make([]byte, length)
			if _, err := io.ReadFull(c.out, buf); err != nil {
				return
			}
			var m map[string]any
			json.Unmarshal(buf, &m)
			c.msgs <- m
		}
	}()
}

func (c *client) next() map[string]any {
	c.t.Helper()
	select {
	case m, ok := <-c.msgs:
		if !ok {
			c.t.Fatalf("the server closed the connection; events so far: %v", c.events)
		}
		return m
	case <-time.After(guard):
		c.t.Fatalf("timed out waiting for the server; events so far: %v", c.events)
		return nil
	}
}

// request sends a request and returns its response body, queueing events that
// arrive first.
func (c *client) request(command string, args any) map[string]any {
	c.t.Helper()
	seq := c.send(command, args)
	for {
		m := c.next()
		if m["type"] == "event" {
			c.events = append(c.events, m)
			continue
		}
		if int(m["request_seq"].(float64)) != seq {
			c.t.Fatalf("response to %v while waiting for %d", m["request_seq"], seq)
		}
		if m["success"] != true {
			c.t.Fatalf("%s failed: %v", command, m["message"])
		}
		body, _ := m["body"].(map[string]any)
		return body
	}
}

func (c *client) fail(command string, args any) string {
	c.t.Helper()
	seq := c.send(command, args)
	for {
		m := c.next()
		if m["type"] == "event" {
			c.events = append(c.events, m)
			continue
		}
		if int(m["request_seq"].(float64)) == seq {
			if m["success"] == true {
				c.t.Fatalf("%s succeeded, want a failure", command)
			}
			return m["message"].(string)
		}
	}
}

// waitEvent returns the next event called name, in order.
func (c *client) waitEvent(name string) map[string]any {
	c.t.Helper()
	for {
		for i, e := range c.events {
			if e["event"] == name {
				c.events = append(c.events[:i], c.events[i+1:]...)
				b, _ := e["body"].(map[string]any)
				return b
			}
		}
		m := c.next()
		if m["type"] == "event" {
			c.events = append(c.events, m)
		}
	}
}

func (c *client) outputText() string {
	var sb strings.Builder
	for _, e := range c.events {
		if e["event"] == "output" {
			sb.WriteString(e["body"].(map[string]any)["output"].(string))
		}
	}
	return sb.String()
}

// program writes src to a temp dir and returns its path.
func program(t *testing.T, src string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "prog.tsv")
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func (c *client) breakAt(path string, lines ...int) []any {
	var bps []map[string]any
	for _, l := range lines {
		bps = append(bps, map[string]any{"line": l})
	}
	body := c.request("setBreakpoints", map[string]any{"source": map[string]any{"path": path}, "breakpoints": bps})
	return body["breakpoints"].([]any)
}

func (c *client) start() {
	c.waitEvent("initialized")
	c.request("configurationDone", nil)
}

func num(v any) int { return int(v.(float64)) }

func (c *client) stackTop(thread int) map[string]any {
	body := c.request("stackTrace", map[string]any{"threadId": thread})
	return body["stackFrames"].([]any)[0].(map[string]any)
}

func (c *client) stopLine(thread int) int { return num(c.stackTop(thread)["line"]) }

// vars returns the variables of a frame's scope called scope, by name.
func (c *client) vars(frame int, scope string) map[string]map[string]any {
	c.t.Helper()
	scopes := c.request("scopes", map[string]any{"frameId": frame})["scopes"].([]any)
	for _, s := range scopes {
		sc := s.(map[string]any)
		if sc["name"] == scope {
			return c.children(num(sc["variablesReference"]))
		}
	}
	c.t.Fatalf("no scope %q in %v", scope, scopes)
	return nil
}

func (c *client) children(ref int) map[string]map[string]any {
	out := map[string]map[string]any{}
	for _, v := range c.request("variables", map[string]any{"variablesReference": ref})["variables"].([]any) {
		m := v.(map[string]any)
		out[m["name"].(string)] = m
	}
	return out
}

const mainSrc = `class P {
  x: number
  constructor(x: number) { this.x = x }
  twice(): number {
    const r = this.x * 2
    return r
  }
}
function add(a: number, b: number): number {
  const s = a + b
  return s
}
function counter(): () => number {
  let n = 10
  return () => {
    n = n + 1
    return n
  }
}
const p = new P(4)
const next = counter()
let total = add(1, 2)
total = total + p.twice()
total = total + next()
console.log(total)
`

func TestDAPBreakpointStackVariablesAndStepping(t *testing.T) {
	path := program(t, mainSrc)
	c := newClient(t, path)
	bps := c.breakAt(path, 10)
	if b := bps[0].(map[string]any); b["verified"] != true || num(b["line"]) != 10 {
		t.Fatalf("breakpoint = %v", b)
	}
	c.start()
	stop := c.waitEvent("stopped")
	if stop["reason"] != "breakpoint" || num(stop["threadId"]) != 1 {
		t.Fatalf("stopped = %v", stop)
	}
	body := c.request("stackTrace", map[string]any{"threadId": 1})
	frames := body["stackFrames"].([]any)
	if len(frames) != 2 {
		t.Fatalf("frames = %v", frames)
	}
	top := frames[0].(map[string]any)
	if top["name"] != "add" || num(top["line"]) != 10 || num(top["column"]) != 3 {
		t.Errorf("top frame = %v", top)
	}
	if src := top["source"].(map[string]any); src["path"] != path {
		t.Errorf("source = %v", src)
	}
	if f := frames[1].(map[string]any); f["name"] != "<module>" || num(f["line"]) != 22 {
		t.Errorf("caller = %v", f)
	}

	locals := c.vars(num(top["id"]), "Locals")
	if locals["a"]["value"] != "1" || locals["b"]["value"] != "2" || locals["a"]["type"] != "number" {
		t.Errorf("locals = %v", locals)
	}
	if _, live := locals["s"]; live {
		t.Errorf("s is not live before its declaration: %v", locals)
	}

	// Step over: the line runs and s is live.
	c.request("next", map[string]any{"threadId": 1})
	if got := c.waitEvent("stopped"); got["reason"] != "step" {
		t.Fatalf("stopped = %v", got)
	}
	if line := c.stopLine(1); line != 11 {
		t.Fatalf("next stopped at line %d, want 11", line)
	}
	top = c.stackTop(1)
	if v := c.vars(num(top["id"]), "Locals")["s"]; v == nil || v["value"] != "3" {
		t.Errorf("s = %v", v)
	}

	// Evaluate in the frame.
	ev := c.request("evaluate", map[string]any{"expression": "s * a + b", "frameId": top["id"]})
	if ev["result"] != "5" {
		t.Errorf("evaluate = %v", ev)
	}

	// Step out returns to the caller, mid-line 21.
	c.request("stepOut", map[string]any{"threadId": 1})
	c.waitEvent("stopped")
	if top = c.stackTop(1); top["name"] != "<module>" {
		t.Errorf("after step out: %v", top)
	}

	// Step over line 22's remainder, then into the call of twice() on line 23.
	c.request("next", map[string]any{"threadId": 1})
	c.waitEvent("stopped")
	if line := c.stopLine(1); line != 23 {
		t.Fatalf("line = %d, want 23", line)
	}
	c.request("stepIn", map[string]any{"threadId": 1})
	c.waitEvent("stopped")
	if top = c.stackTop(1); top["name"] != "P.twice" || num(top["line"]) != 5 {
		t.Fatalf("step into: %v", top)
	}

	// this and its fields.
	locals = c.vars(num(top["id"]), "Locals")
	this := locals["this"]
	if this == nil || num(this["variablesReference"]) == 0 {
		t.Fatalf("this = %v in %v", this, locals)
	}
	if f := c.children(num(this["variablesReference"])); f["x"]["value"] != "4" {
		t.Errorf("fields of this = %v", f)
	}
	if ev = c.request("evaluate", map[string]any{"expression": "this.x * 3", "frameId": top["id"]}); ev["result"] != "12" {
		t.Errorf("evaluate this.x * 3 = %v", ev)
	}

	// Evaluation is read-only and reports a position inside the expression.
	if msg := c.fail("evaluate", map[string]any{"expression": "this.x = 9", "frameId": top["id"]}); !strings.Contains(msg, "<expr>:1:8: evaluation is read-only") {
		t.Errorf("assignment message = %q", msg)
	}
	if msg := c.fail("evaluate", map[string]any{"expression": "nope + 1", "frameId": top["id"]}); !strings.Contains(msg, "<expr>:1:1:") {
		t.Errorf("unknown name message = %q", msg)
	}

	// Step out of twice, then continue to the end.
	c.request("continue", map[string]any{"threadId": 1})
	exited := c.waitEvent("exited")
	if num(exited["exitCode"]) != 0 {
		t.Errorf("exited = %v", exited)
	}
	c.waitEvent("terminated")
	if got := c.outputText(); got != "22\n" {
		t.Errorf("program output = %q", got)
	}
}

func TestDAPClosureUpvalues(t *testing.T) {
	path := program(t, mainSrc)
	c := newClient(t, path)
	c.breakAt(path, 16)
	c.start()
	c.waitEvent("stopped")
	top := c.stackTop(1)
	if top["name"] != "<anonymous>" && !strings.Contains(top["name"].(string), "anonymous") && !strings.Contains(top["name"].(string), "<") {
		t.Fatalf("frame = %v", top)
	}
	up := c.vars(num(top["id"]), "Closure")
	if up["n"] == nil || up["n"]["value"] != "10" || up["n"]["type"] != "number" {
		t.Fatalf("closure scope = %v", up)
	}
	if ev := c.request("evaluate", map[string]any{"expression": "n + 5", "frameId": top["id"]}); ev["result"] != "15" {
		t.Errorf("evaluate over an upvalue = %v", ev)
	}
	// The closure value in the caller shows its captured variable as a child.
	frames := c.request("stackTrace", map[string]any{"threadId": 1})["stackFrames"].([]any)
	mod := frames[len(frames)-1].(map[string]any)
	g := c.vars(num(mod["id"]), "Globals")
	if g["next"] == nil || num(g["next"]["variablesReference"]) == 0 {
		t.Fatalf("globals = %v", g)
	}
	if kids := c.children(num(g["next"]["variablesReference"])); kids["n"]["value"] != "10" {
		t.Errorf("closure children = %v", kids)
	}
	c.request("continue", map[string]any{"threadId": 1})
	c.waitEvent("terminated")
}

func TestDAPArraysMapsAndSets(t *testing.T) {
	path := program(t, `const xs = [1, 2, 3]
const m = new Map<string, number>()
m.set("a", 1)
m.set("b", 2)
const s = new Set<number>()
s.add(7)
console.log(xs.length, m.size, s.size)
`)
	c := newClient(t, path)
	c.breakAt(path, 7)
	c.start()
	c.waitEvent("stopped")
	top := c.stackTop(1)
	g := c.vars(num(top["id"]), "Globals")
	if g["xs"]["value"] != "Array(3)" {
		t.Errorf("xs = %v", g["xs"])
	}
	if e := c.children(num(g["xs"]["variablesReference"])); e["[1]"]["value"] != "2" {
		t.Errorf("elements = %v", e)
	}
	if g["m"]["value"] != "Map<string, number>(2)" {
		t.Errorf("m = %v", g["m"])
	}
	if e := c.children(num(g["m"]["variablesReference"])); e[`'b'`]["value"] != "2" {
		t.Errorf("map entries = %v", e)
	}
	if e := c.children(num(g["s"]["variablesReference"])); e["[0]"]["value"] != "7" {
		t.Errorf("set entries = %v", e)
	}
	c.request("continue", map[string]any{"threadId": 1})
	c.waitEvent("terminated")
}

func TestDAPBreakpointCondition(t *testing.T) {
	path := program(t, `let sum = 0
for (let i = 0; i < 5; i++) {
  sum = sum + i
}
console.log(sum)
`)
	c := newClient(t, path)
	body := c.request("setBreakpoints", map[string]any{"source": map[string]any{"path": path},
		"breakpoints": []map[string]any{{"line": 3, "condition": "i === 3"}}})
	if len(body["breakpoints"].([]any)) != 1 {
		t.Fatal(body)
	}
	c.start()
	c.waitEvent("stopped")
	top := c.stackTop(1)
	if v := c.vars(num(top["id"]), "Locals")["i"]; v == nil || v["value"] != "3" {
		t.Fatalf("i = %v", v)
	}
	c.request("continue", map[string]any{"threadId": 1})
	c.waitEvent("terminated")
}

func TestDAPPauseOnExceptions(t *testing.T) {
	src := `function boom(): void {
  throw new Error("bad")
}
try {
  boom()
} catch (e) {
  console.log("caught")
}
boom()
`
	t.Run("uncaught only", func(t *testing.T) {
		path := program(t, src)
		c := newClient(t, path)
		c.request("setExceptionBreakpoints", map[string]any{"filters": []string{"uncaught"}})
		c.start()
		stop := c.waitEvent("stopped")
		if stop["reason"] != "exception" || !strings.Contains(stop["text"].(string), "Error: bad") {
			t.Fatalf("stopped = %v", stop)
		}
		if line := c.stopLine(1); line != 2 {
			t.Errorf("stopped at line %d, want 2, the throw", line)
		}
		c.request("continue", map[string]any{"threadId": 1})
		exited := c.waitEvent("exited")
		if num(exited["exitCode"]) != 1 {
			t.Errorf("exited = %v", exited)
		}
		c.waitEvent("terminated")
		if out := c.outputText(); !strings.Contains(out, "caught") || !strings.Contains(out, "Uncaught Error: bad") {
			t.Errorf("output = %q", out)
		}
	})
	t.Run("all", func(t *testing.T) {
		path := program(t, src)
		c := newClient(t, path)
		c.request("setExceptionBreakpoints", map[string]any{"filters": []string{"all"}})
		c.start()
		c.waitEvent("stopped") // the caught one
		c.request("continue", map[string]any{"threadId": 1})
		c.waitEvent("stopped") // the uncaught one
		c.request("continue", map[string]any{"threadId": 1})
		c.waitEvent("exited")
		c.waitEvent("terminated")
	})
}

func TestDAPFibersAreThreads(t *testing.T) {
	path := program(t, `async function worker(n: number): Promise<number> {
  await Promise.resolve(0)
  const r = n * 2
  return r
}
async function main(): Promise<void> {
  const a = worker(1)
  const b = worker(2)
  console.log(await a + await b)
}
main()
`)
	c := newClient(t, path)
	c.breakAt(path, 3)
	c.start()
	first := num(c.waitEvent("stopped")["threadId"])
	threads := c.request("threads", nil)["threads"].([]any)
	if len(threads) < 3 {
		t.Fatalf("threads = %v, want main plus two workers", threads)
	}
	names := map[string]int{}
	for _, th := range threads {
		names[th.(map[string]any)["name"].(string)]++
	}
	if names["worker"] != 2 {
		t.Errorf("thread names = %v", names)
	}
	// Each worker is stopped in turn: the stack of its own thread.
	if first == 1 {
		t.Errorf("stopped in the main fiber, want a worker")
	}
	if top := c.stackTop(first); top["name"] != "async worker" || num(top["line"]) != 3 {
		t.Errorf("stack of thread %d = %v", first, top)
	}
	c.request("continue", map[string]any{"threadId": first})
	second := num(c.waitEvent("stopped")["threadId"])
	if second == first {
		t.Errorf("both stops in thread %d", first)
	}
	c.request("continue", map[string]any{"threadId": second})
	c.waitEvent("exited")
	c.waitEvent("terminated")
	if got := c.outputText(); got != "6\n" {
		t.Errorf("output = %q", got)
	}
}

func TestDAPExitCode(t *testing.T) {
	path := program(t, "process.exit(3)\n")
	c := newClient(t, path)
	c.start()
	if exited := c.waitEvent("exited"); num(exited["exitCode"]) != 3 {
		t.Errorf("exited = %v", exited)
	}
	c.waitEvent("terminated")
	c.request("disconnect", nil)
	if err := <-c.served; err != nil {
		t.Errorf("serve = %v", err)
	}
}

func TestDAPStopOnEntryAndRunning(t *testing.T) {
	path := program(t, "console.log(1)\nconsole.log(2)\n")
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	srv := NewServer(inR, outW)
	go srv.Serve()
	c := &client{t: t, in: inW, out: bufio.NewReader(outR)}
	t.Cleanup(func() { inW.Close() })
	c.pump()
	c.request("initialize", nil)
	c.request("launch", map[string]any{"program": path, "stopOnEntry": true})
	c.start()
	if stop := c.waitEvent("stopped"); stop["reason"] != "entry" {
		t.Fatalf("stopped = %v", stop)
	}
	if line := c.stopLine(1); line != 1 {
		t.Errorf("entry line = %d", line)
	}
	c.request("next", map[string]any{"threadId": 1})
	c.waitEvent("stopped")
	if line := c.stopLine(1); line != 2 {
		t.Errorf("after next, line = %d", line)
	}
	c.request("continue", map[string]any{"threadId": 1})
	c.waitEvent("terminated")
	if got := c.outputText(); got != "1\n2\n" {
		t.Errorf("output = %q", got)
	}
}

func TestDAPErrors(t *testing.T) {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	go NewServer(inR, outW).Serve()
	c := &client{t: t, in: inW, out: bufio.NewReader(outR)}
	t.Cleanup(func() { inW.Close() })
	c.pump()
	if msg := c.fail("threads", nil); !strings.Contains(msg, "launch") {
		t.Errorf("before launch: %q", msg)
	}
	if msg := c.fail("launch", map[string]any{}); !strings.Contains(msg, "program") {
		t.Errorf("launch without a program: %q", msg)
	}
	if msg := c.fail("launch", map[string]any{"program": "/no/such.tsv"}); !strings.Contains(msg, "no such file") {
		t.Errorf("launch of a missing file: %q", msg)
	}
	bad := program(t, "let x: number = \"s\"\n")
	if msg := c.fail("launch", map[string]any{"program": bad}); !strings.Contains(msg, "prog.tsv:1:") {
		t.Errorf("launch of a program with a type error: %q", msg)
	}
}
