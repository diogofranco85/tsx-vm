// Package dev is `tsv dev`: it runs a program and keeps it running while its
// sources change (spec/hotreload.md).
package dev

import (
	"crypto/sha256"
	"os"
	"sort"
	"time"
)

// Watcher polls a set of files by mtime and size, confirms a change by
// content hash and holds it back until the files have been quiet for the
// debounce interval. Poll takes the time as an argument, so a test drives it
// with a fake clock and never sleeps.
//
// ponytail: a write that keeps both mtime and size (a same-length edit inside
// one timestamp tick) is not seen; use inotify through a dependency when that
// matters. Editor temp files are never seen: only the files the program is
// made of are polled.
type Watcher struct {
	debounce time.Duration
	files    map[string]fileState
	dirty    map[string]bool
	last     time.Time
}

type fileState struct {
	exists bool
	mod    time.Time
	size   int64
	hash   [sha256.Size]byte
}

// NewWatcher makes a watcher that reports changes after debounce of quiet.
func NewWatcher(debounce time.Duration) *Watcher {
	return &Watcher{debounce: debounce, files: map[string]fileState{}, dirty: map[string]bool{}}
}

func stateOf(path string) fileState {
	st, err := os.Stat(path)
	if err != nil || !st.Mode().IsRegular() {
		return fileState{}
	}
	return fileState{exists: true, mod: st.ModTime(), size: st.Size()}
}

func hashOf(path string, s fileState) fileState {
	if data, err := os.ReadFile(path); err == nil {
		s.hash = sha256.Sum256(data)
	}
	return s
}

// Set replaces the watched paths. A path already watched keeps its state; a
// new one starts from what is on disk now.
func (w *Watcher) Set(paths []string) {
	next := make(map[string]fileState, len(paths))
	for _, p := range paths {
		if s, ok := w.files[p]; ok {
			next[p] = s
		} else {
			next[p] = hashOf(p, stateOf(p))
		}
	}
	w.files = next
	for p := range w.dirty {
		if _, ok := next[p]; !ok {
			delete(w.dirty, p)
		}
	}
}

// Poll looks at every file once and returns the sorted paths that changed,
// once nothing changed for the debounce interval; until then it returns nil.
func (w *Watcher) Poll(now time.Time) []string {
	for p, old := range w.files {
		cur := stateOf(p)
		if cur.exists == old.exists && cur.mod.Equal(old.mod) && cur.size == old.size {
			continue
		}
		cur = hashOf(p, cur)
		w.files[p] = cur
		if cur.exists != old.exists || cur.hash != old.hash {
			w.dirty[p] = true
			w.last = now
		}
	}
	if len(w.dirty) == 0 || now.Sub(w.last) < w.debounce {
		return nil
	}
	out := make([]string, 0, len(w.dirty))
	for p := range w.dirty {
		out = append(out, p)
	}
	clear(w.dirty)
	sort.Strings(out)
	return out
}
