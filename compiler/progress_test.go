package compiler

import (
	"bytes"
	"strings"
	"testing"
)

func TestProgressNonTTY(t *testing.T) {
	var b bytes.Buffer
	p := NewProgress(&b, nil)
	p.begin("a@v1", "download")
	p.set(0.5)
	if b.Len() != 0 {
		t.Fatalf("non-TTY printed before the package finished: %q", b.String())
	}
	p.end(true)
	p.begin("b@v1", "cache")
	p.end(true)
	p.begin("c@v1", "vendor")
	p.end(true)
	p.end(true) // no-op: already ended
	p.Summary()
	got := b.String()
	for _, s := range []string{"[1/1 100%] a@v1  download  100%", "c@v1  vendor  100%", "[3/3 100%] c@v1  vendor  100%", "installed 3 packages (1 downloaded, 1 from cache, 1 from vendor)"} {
		if !strings.Contains(got, s) {
			t.Errorf("missing %q in\n%s", s, got)
		}
	}
	if strings.Contains(got, "\r") {
		t.Error("non-TTY output has \\r")
	}
}

func TestProgressPercent(t *testing.T) {
	p := NewProgress(&bytes.Buffer{}, nil)
	p.begin("a@v1", "download")
	p.end(true)
	p.begin("b@v1", "download")
	p.begin("x", "download") // total 3, done 1
	p.set(0.5)
	if got := p.totalPct(); got != 50 { // (1+0.5)/3
		t.Errorf("totalPct = %d, want 50", got)
	}
	var nilp *Progress
	nilp.begin("a", "b") // nil is silent
	nilp.Summary()
}
