package compiler

import (
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
)

// Progress reports package downloads of `tsv install`, `add` and `update`.
// The nil value is silent (builds, the language server). On a terminal the
// current package is redrawn in place; elsewhere only finished packages print.
type Progress struct {
	w         io.Writer
	tty       bool
	total     int // packages seen so far; the graph is discovered while walking
	done      int
	name, src string
	pct       int // last drawn percent of the current package
	by        map[string]int
	active    bool
	totalFrac float64
	frac      float64
}

// NewProgress writes to w; f decides the TTY mode (nil or a pipe: not a TTY).
func NewProgress(w io.Writer, f *os.File) *Progress {
	p := &Progress{w: w, by: map[string]int{}}
	if f != nil {
		if st, err := f.Stat(); err == nil && st.Mode()&os.ModeCharDevice != 0 {
			p.tty = true
		}
	}
	return p
}

var installProgress *Progress

// SetProgress turns progress output on for the package commands (nil = off).
func SetProgress(p *Progress) { installProgress = p }

// totalPct is the overall percent: finished packages plus the current fraction.
func (p *Progress) totalPct() int {
	if p.total == 0 {
		return 0
	}
	return int((float64(p.done) + p.frac) / float64(p.total) * 100)
}

func (p *Progress) begin(name, src string) {
	if p == nil {
		return
	}
	p.total++
	p.name, p.src, p.frac, p.pct, p.active = name, src, 0, -1, true
	if src != "download" {
		p.frac = 1
	}
	p.draw()
}

// set records the current package's fraction (0..1).
func (p *Progress) set(f float64) {
	if p == nil || !p.active {
		return
	}
	if f > 1 {
		f = 1
	}
	p.frac = f
	if int(f*100) != p.pct {
		p.draw()
	}
}

func (p *Progress) line(final bool) string {
	k, own := p.done+1, int(p.frac*100)
	if final {
		k, own = p.done, 100
	}
	return fmt.Sprintf("[%d/%d %3d%%] %s  %s  %3d%%", k, p.total, p.totalPct(), p.name, p.src, own)
}

func (p *Progress) draw() {
	p.pct = int(p.frac * 100)
	if p.tty {
		fmt.Fprint(p.w, "\r\x1b[K"+p.line(false))
	}
}

func (p *Progress) end(ok bool) {
	if p == nil || !p.active {
		return
	}
	p.active = false
	if !ok {
		if p.tty {
			fmt.Fprint(p.w, "\r\x1b[K")
		}
		return
	}
	p.done++
	p.by[p.src]++
	p.frac = 0 // the package is inside done now
	if p.tty {
		fmt.Fprint(p.w, "\r\x1b[K")
	}
	fmt.Fprintln(p.w, p.line(true))
}

// copied reports a copy into vendor/ (not a package of its own: no counter).
func (p *Progress) copied(name, dest string) {
	if p == nil {
		return
	}
	fmt.Fprintf(p.w, "%s  copied to %s  100%%\n", name, dest)
}

// Summary prints "installed 3 packages (2 downloaded, 1 from cache)".
func (p *Progress) Summary() {
	if p == nil || p.done == 0 {
		return
	}
	var parts []string
	for src, n := range p.by {
		if src == "download" {
			parts = append(parts, fmt.Sprintf("%d downloaded", n))
		} else {
			parts = append(parts, fmt.Sprintf("%d from %s", n, src))
		}
	}
	sort.Strings(parts)
	s := "s"
	if p.done == 1 {
		s = ""
	}
	fmt.Fprintf(p.w, "installed %d package%s (%s)\n", p.done, s, strings.Join(parts, ", "))
}
