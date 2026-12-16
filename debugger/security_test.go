package debugger

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// Security P0-A: tsv debug --port needs the token, and the command line's
// program and permissions win over what the client asks for.

type lockedBuf struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}
func (l *lockedBuf) String() string { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

// listen starts ListenAndServe and returns its address and token.
func listen(t *testing.T, cfg Config) (addr, token string) {
	t.Helper()
	log := &lockedBuf{}
	go ListenAndServe("127.0.0.1:0", cfg, log)
	re := regexp.MustCompile(`listening on (\S+)\ntsv debug: token ([0-9a-f]{32})`)
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if m := re.FindStringSubmatch(log.String()); m != nil {
			return m[1], m[2]
		}
	}
	t.Fatalf("no address and token in %q", log.String())
	return
}

func frame(command string, args any) string {
	body, _ := json.Marshal(map[string]any{"seq": 1, "type": "request", "command": command, "arguments": args})
	return fmt.Sprintf("Content-Length: %d\r\n\r\n%s", len(body), body)
}

// reply reads one DAP message from c.
func reply(t *testing.T, r *bufio.Reader) map[string]any {
	t.Helper()
	length := -1
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return nil
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			break
		}
		fmt.Sscanf(line, "Content-Length: %d", &length)
	}
	buf := make([]byte, length)
	if _, err := io.ReadFull(r, buf); err != nil {
		return nil
	}
	var m map[string]any
	json.Unmarshal(buf, &m)
	return m
}

func dial(t *testing.T, addr string) (net.Conn, *bufio.Reader) {
	c, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	c.SetDeadline(time.Now().Add(10 * time.Second))
	t.Cleanup(func() { c.Close() })
	return c, bufio.NewReader(c)
}

func TestTCPNeedsTheToken(t *testing.T) {
	addr, token := listen(t, Config{Path: "x.tsv"})
	// No token: the launch of any program is refused and the connection closed.
	c, r := dial(t, addr)
	io.WriteString(c, frame("launch", map[string]any{"program": "/etc/x.tsv", "allow": []string{"--allow-all"}}))
	if m := reply(t, r); m == nil || m["success"] != false {
		t.Errorf("launch without token: %v", m)
	}
	if reply(t, r) != nil {
		t.Error("connection stayed open after a failed authentication")
	}
	// A wrong token, same.
	c, r = dial(t, addr)
	io.WriteString(c, frame("authenticate", map[string]any{"token": strings.Repeat("0", 32)}))
	if m := reply(t, r); m == nil || m["success"] != false {
		t.Errorf("wrong token: %v", m)
	}
	// An HTTP request is not a DAP client.
	c, r = dial(t, addr)
	io.WriteString(c, "GET / HTTP/1.1\r\nHost: x\r\n\r\n")
	if reply(t, r) != nil {
		t.Error("answered an HTTP request")
	}
	// The right token still gets in after the failed attempts.
	c, r = dial(t, addr)
	io.WriteString(c, frame("authenticate", map[string]any{"token": token}))
	if m := reply(t, r); m == nil || m["success"] != true {
		t.Errorf("right token: %v", m)
	}
	io.WriteString(c, frame("initialize", map[string]any{}))
	if m := reply(t, r); m == nil || m["success"] != true {
		t.Errorf("initialize after auth: %v", m)
	}
}

func TestLaunchCannotOverrideTheCommandLine(t *testing.T) {
	dir := t.TempDir()
	prog := filepath.Join(dir, "good.tsv")
	other := filepath.Join(dir, "other.tsv")
	body := "import { process } from \"tsv:process\"\nconsole.log(process.env.get(\"HOME\"))\n"
	os.WriteFile(prog, []byte(body), 0o644)
	os.WriteFile(other, []byte("console.log(\"other\")\n"), 0o644)
	addr, token := listen(t, Config{Path: prog})
	c, r := dial(t, addr)
	io.WriteString(c, frame("authenticate", map[string]any{"token": token}))
	reply(t, r)
	io.WriteString(c, frame("launch", map[string]any{"program": other, "allow": []string{"--allow-all"}}))
	io.WriteString(c, frame("configurationDone", nil))
	var out strings.Builder
	for i := 0; i < 20; i++ {
		m := reply(t, r)
		if m == nil {
			break
		}
		if m["event"] == "output" {
			out.WriteString(fmt.Sprint(m["body"]))
		}
		if m["event"] == "terminated" || m["event"] == "exited" {
			break
		}
	}
	// The CLI's program ran (not "other"), and --allow-all from the client did
	// not grant it the environment.
	if strings.Contains(out.String(), "other") || !strings.Contains(out.String(), "denied") {
		t.Errorf("launch overrode the command line: %s", out.String())
	}
}

func TestListenRejectsNonLoopback(t *testing.T) {
	if err := ListenAndServe("0.0.0.0:0", Config{}, io.Discard); err == nil || !strings.Contains(err.Error(), "loopback") {
		t.Errorf("%v", err)
	}
}

// Security P3: an unauthenticated client cannot make the server buffer a
// header line (or a header block) of any size.
func TestHeaderLineAndBlockAreBounded(t *testing.T) {
	addr, _ := listen(t, Config{Path: "x.tsv"})
	c, r := dial(t, addr)
	go io.WriteString(c, "Content-Length: "+strings.Repeat("1", 200<<10)) // no newline
	if _, err := r.ReadByte(); err == nil {
		t.Error("a 200 KiB header line was accepted")
	}
	c, r = dial(t, addr)
	go io.WriteString(c, "Content-Length: 2\r\n"+strings.Repeat("X-A: b\r\n", 100))
	if _, err := r.ReadByte(); err == nil {
		t.Error("100 header lines were accepted")
	}
	// A normal framed message still works.
	if m := func() map[string]any {
		c, r := dial(t, addr)
		io.WriteString(c, frame("authenticate", map[string]any{"token": "wrong"}))
		return reply(t, r)
	}(); m == nil {
		t.Error("a normal message got no answer")
	}
}
