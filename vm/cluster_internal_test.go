package vm

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestFrames(t *testing.T) {
	var b bytes.Buffer
	for _, f := range []struct {
		k byte
		p string
	}{{'m', `{"a":[1,"x\ny"]}`}, {'o', ""}, {'l', "127.0.0.1\t80\t4"}} {
		if err := writeFrame(&b, f.k, f.p); err != nil {
			t.Fatal(err)
		}
	}
	r := bufio.NewReader(&b)
	for _, want := range []string{`{"a":[1,"x\ny"]}`, "", "127.0.0.1\t80\t4"} {
		_, p, err := readFrame(r)
		if err != nil || p != want {
			t.Fatalf("got %q %v, want %q", p, err, want)
		}
	}
	if _, _, err := readFrame(r); err != io.EOF {
		t.Errorf("end: %v", err)
	}
	if err := writeFrame(&b, 'm', "two\nlines"); err == nil {
		t.Error("a payload with a raw newline must be refused")
	}
	// a frame longer than the reader's buffer still arrives whole
	big := strings.Repeat("x", 300<<10)
	writeFrame(&b, 'm', big)
	if _, p, err := readFrame(bufio.NewReaderSize(&b, 16)); err != nil || p != big {
		t.Errorf("long frame: %d %v", len(p), err)
	}
}

func TestIPCOrderAndCloseFlushes(t *testing.T) {
	r, w, _ := os.Pipe()
	c := newIPC(os.Stdin, w) // the read end of c is unused here
	for i := 0; i < 100; i++ {
		c.send('m', strings.Repeat("a", i))
	}
	c.closeWrite()
	br := bufio.NewReader(r)
	for i := 0; i < 100; i++ {
		_, p, err := readFrame(br)
		if err != nil || len(p) != i {
			t.Fatalf("frame %d: %d %v", i, len(p), err)
		}
	}
	if _, _, err := readFrame(br); err != io.EOF {
		t.Errorf("want EOF after the queue, got %v", err)
	}
	if c.send('m', "late") {
		t.Error("send on a closed channel must report false")
	}
}

// The bootstrap carries the permissions as they are: nil still denies, a
// "" scope still grants the class, DenyWrite and All survive.
func TestBootstrapKeepsPermissions(t *testing.T) {
	in := bootstrap{ID: 2, Image: []byte{1, 2, 3}, Manifest: "m.json", Args: []string{"a.tsv", "x"},
		Perms: Permissions{Read: []string{"/data"}, Write: nil, Env: []string{""}, Net: []string{"127.0.0.1:80"},
			Sys: []string{"hostname"}, Run: nil, DenyWrite: []string{"/p/tsv.package.json"}}}
	raw, _ := json.Marshal(in)
	var out bootstrap
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(in, out) {
		t.Errorf("round trip:\n in %+v\nout %+v", in, out)
	}
	all, _ := json.Marshal(bootstrap{Perms: AllowAll()})
	var back bootstrap
	json.Unmarshal(all, &back)
	if !back.Perms.All {
		t.Error("All lost")
	}
}

func TestWorkerEnv(t *testing.T) {
	for _, bad := range []string{"LD_PRELOAD=/x.so", "TSV_VERIFY=0", "GODEBUG=x=1", "DYLD_INSERT_LIBRARIES=/x", "NOEQUALS", "=v"} {
		if _, err := workerEnv([]string{bad}); err == nil {
			t.Errorf("%q must be refused", bad)
		}
	}
	env, err := workerEnv([]string{"PORT=80", "A=b=c"})
	if err != nil || env[len(env)-1] != "A=b=c" || env[len(env)-2] != "PORT=80" {
		t.Errorf("env: %v %v", err, env[len(env)-2:])
	}
}
