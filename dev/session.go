package dev

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/diogofranco85/tsx-vm/compiler"
	"github.com/diogofranco85/tsx-vm/vm"
)

// Config says what to run and how.
type Config struct {
	Entry string
	Args  []string
	Perms vm.Permissions
	// Manifest and Build carry the manifest permissions (stage 26a).
	Manifest string
	Build    compiler.BuildOptions
	// Resolve, when set, recomputes Perms, Manifest and Build on every fresh
	// start, so an edit of tsv.package.json takes effect on the restart.
	Resolve func() (vm.Permissions, string, compiler.BuildOptions, error)
	// EnvFiles are the dotenv files in use; they are watched, and read again
	// on every start.
	EnvFiles []string
	// Stdout and Stderr carry the program's own output; Status the lines of
	// tsv dev itself.
	Stdout, Stderr, Status io.Writer
	// Read supplies sources; nil reads the disk. Tests feed it a map.
	Read compiler.ReadFunc
	// Debounce, Poll and Grace default to 100 ms, 25 ms and 3 s. Grace is how
	// long a program gets to finish after SIGTERM before it is interrupted.
	Debounce, Poll, Grace time.Duration
}

// Kind classifies what happened to a change.
type Kind int

// The outcomes of a change.
const (
	Reloaded  Kind = iota // applied live, state kept
	Restarted             // the process was restarted
	Rejected              // the build failed: the running version stays
	Unchanged             // nothing the program runs differs
)

// Event is the result of applying a change; Text is also what the status line
// printed.
type Event struct {
	Kind Kind
	Text string
}

// run is one process lifetime: a machine on its own goroutine.
type run struct {
	m         *vm.Machine
	done      chan struct{}
	interrupt atomic.Bool
}

// Session runs a program and applies changes to it. Its methods are called
// from one goroutine at a time (Run, or a test).
type Session struct {
	cfg    Config
	mu     sync.Mutex // serializes the status writer
	img    *vm.Image  // the running program; nil when none runs
	r      *run
	watch  *Watcher
	files  []string // the source files of the last build that loaded
	auto   []string // the files tsv.autoImport matched at the last track
	autoOn bool
	autoAt time.Time
	// sig is the signal that ended the session (SetSignal): the one the
	// program's handlers get. SIGTERM when none was recorded.
	sig atomic.Value
}

// New prepares a session; nothing runs until Start or Run.
func New(cfg Config) *Session {
	if cfg.Read == nil {
		cfg.Read = func(p string) ([]byte, error) { return osRead(p) }
	}
	if cfg.Debounce == 0 {
		cfg.Debounce = 100 * time.Millisecond
	}
	if cfg.Poll == 0 {
		cfg.Poll = 25 * time.Millisecond
	}
	if cfg.Grace == 0 {
		cfg.Grace = 3 * time.Second
	}
	return &Session{cfg: cfg, watch: NewWatcher(cfg.Debounce)}
}

func (s *Session) say(format string, args ...any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cfg.Status != nil {
		fmt.Fprintf(s.cfg.Status, "tsv dev: "+format+"\n", args...)
	}
}

func (s *Session) event(k Kind, format string, args ...any) Event {
	text := fmt.Sprintf(format, args...)
	s.say("%s", text)
	return Event{Kind: k, Text: text}
}

// Start builds the program from scratch and runs it. A build error is
// reported and leaves nothing running, until a change fixes it.
func (s *Session) Start() Event { return s.fresh("starting") }

// Restart stops the running program, if any, and starts a new process.
func (s *Session) Restart(reason string) Event {
	s.say("restarting: %s", reason)
	return s.fresh("restarted")
}

func (s *Session) fresh(verb string) Event {
	s.stop()
	if s.cfg.Resolve != nil {
		perms, man, build, err := s.cfg.Resolve()
		if err != nil {
			s.track(nil)
			return s.event(Rejected, "permissions error, nothing is running; fix it and save\n%s", err)
		}
		s.cfg.Perms, s.cfg.Manifest, s.cfg.Build = perms, man, build
	}
	img, files, err := compiler.BuildImage(s.cfg.Entry, s.cfg.Read, nil, s.cfg.Build)
	s.track(files)
	if err != nil {
		return s.event(Rejected, "type error, nothing is running; fix it and save\n%s", err)
	}
	if err := s.launch(img); err != nil {
		return s.event(Rejected, "cannot start: %s", err)
	}
	return s.event(Restarted, "%s %s (watching %d files)", verb, filepath.Base(s.cfg.Entry), len(s.files))
}

// track updates what is watched: the program's files, the project files that
// govern it and the env files.
func (s *Session) track(files []string) {
	if files != nil {
		s.files = files
	}
	all := append([]string(nil), s.files...)
	if abs, err := filepath.Abs(s.cfg.Entry); err == nil {
		dir := filepath.Dir(abs)
		all = append(all, compiler.ProjectFiles(dir)...)
		// Created later next to the entry, they take over from the ones above.
		all = append(all, filepath.Join(dir, "tsv.config.json"), filepath.Join(dir, "tsv.package.json"))
		// The matched files are in the program already; a new or removed one
		// is noticed by expanding the glob again (autoChanged).
		s.auto, s.autoOn, _ = compiler.AutoImportFiles(s.cfg.Entry)
	}
	for _, f := range s.cfg.EnvFiles {
		if abs, err := filepath.Abs(f); err == nil {
			all = append(all, abs)
		}
	}
	s.watch.Set(all)
}

func (s *Session) launch(img *vm.Image) error {
	host := &vm.Host{Perms: s.cfg.Perms, Manifest: s.cfg.Manifest, Args: append([]string{s.cfg.Entry}, s.cfg.Args...),
		// The session owns the OS signals: the program's handlers are fed
		// through Deliver and Stop, so none is installed behind its back.
		Watch: func(string, bool) {}}
	if len(s.cfg.EnvFiles) > 0 {
		defaults, err := vm.EnvFileDefaults(s.cfg.EnvFiles)
		if err != nil {
			return fmt.Errorf("--env-file: %w", err)
		}
		host.EnvDefaults = defaults
	}
	r := &run{done: make(chan struct{})}
	ready := make(chan *vm.Machine, 1)
	opts := vm.Options{Host: host, Interrupt: &r.interrupt, Start: func(m *vm.Machine) {
		m.EnableReload()
		ready <- m
	}}
	go func() {
		err := vm.RunWith(img.Prog, s.cfg.Stdout, s.cfg.Stderr, opts)
		s.finished(err)
		close(r.done)
	}()
	select {
	case r.m = <-ready:
	case <-r.done: // the machine could not even be built
		return errors.New("the program could not be loaded")
	}
	s.r, s.img = r, img
	return nil
}

// finished reports how a run ended.
func (s *Session) finished(err error) {
	var exit *vm.ExitError
	switch {
	case err == nil:
		s.say("the program finished; waiting for changes")
	case errors.Is(err, vm.ErrInterrupted):
	case errors.As(err, &exit):
		s.say("the program exited with code %d; waiting for changes", exit.Code)
	default:
		if s.cfg.Stderr != nil {
			fmt.Fprintln(s.cfg.Stderr, err)
		}
		s.say("the program failed; waiting for changes")
	}
}

// running reports whether the program is alive.
func (s *Session) running() bool {
	if s.r == nil {
		return false
	}
	select {
	case <-s.r.done:
		return false
	default:
		return true
	}
}

// Done is closed when the current program ends; nil when none was started.
func (s *Session) Done() <-chan struct{} {
	if s.r == nil {
		return nil
	}
	return s.r.done
}

// ask runs fn on the machine's goroutine, at a safe point, and returns its
// result; ok is false when the program ended first.
func ask[T any](r *run, fn func(*vm.Machine) T) (v T, ok bool) {
	res := make(chan T, 1)
	r.m.Post(func(m *vm.Machine) { res <- fn(m) })
	select {
	case v = <-res:
		return v, true
	case <-r.done:
		return v, false
	}
}

// Deliver hands a signal to the program's process.on handlers, as the OS
// would, and reports whether it has any.
func (s *Session) Deliver(name string) bool {
	if !s.running() {
		return false
	}
	ok, _ := ask(s.r, func(m *vm.Machine) bool { return m.SignalIfHandled(name) })
	return ok
}

// stop ends the program: SIGTERM goes to its handlers first and they get the
// grace period; then it is interrupted.
func (s *Session) stop() { s.stopWith("SIGTERM") }

// SetSignal records the signal ("SIGINT" or "SIGTERM") that is ending the
// session, so the program's handlers see that one and not always SIGTERM.
func (s *Session) SetSignal(name string) { s.sig.Store(name) }

func (s *Session) stopWith(name string) {
	if !s.running() {
		return
	}
	if s.Deliver(name) {
		select {
		case <-s.r.done:
			return
		case <-time.After(s.cfg.Grace):
		}
	}
	s.r.interrupt.Store(true)
	s.r.m.Post(func(*vm.Machine) {}) // wake an idle event loop
	<-s.r.done
}

// Stop ends the program for good.
func (s *Session) Stop() { s.stop() }

// Apply rebuilds from the sources and applies the change: live when only
// function bodies differ, by a restart when they cannot, not at all when the
// build fails.
func (s *Session) Apply() Event {
	img, files, err := compiler.BuildImage(s.cfg.Entry, s.cfg.Read, s.priorImage(), s.cfg.Build)
	var re *vm.RestartError
	if errors.As(err, &re) {
		return s.Restart(re.Reason)
	}
	s.track(files)
	if err != nil {
		if !s.running() {
			return s.event(Rejected, "type error, nothing is running; fix it and save\n%s", err)
		}
		return s.event(Rejected, "type error, keeping the running version\n%s", err)
	}
	if !s.running() {
		return s.Restart("the program had ended and a source changed")
	}
	d, err := vm.Plan(s.img, img)
	if errors.As(err, &re) {
		return s.Restart(re.Reason)
	}
	if err != nil {
		return s.event(Rejected, "cannot compare the builds: %s", err)
	}
	if len(d.Swap) == 0 {
		return s.event(Unchanged, "no change to the running code")
	}
	rerr, ok := ask(s.r, func(m *vm.Machine) error { return m.Reload(d) })
	switch {
	case !ok:
		return s.Restart("the program ended while the change was being applied")
	case rerr != nil:
		return s.Restart("cannot apply the change: " + rerr.Error())
	}
	s.img = d.Next
	return s.event(Reloaded, "reloaded %s: %s", strings.Join(d.Files, ", "), plural(d.Code, "function"))
}

// priorImage is the image the next build is seeded from: the running one.
func (s *Session) priorImage() *vm.Image {
	if s.running() {
		return s.img
	}
	return nil
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", n, word)
}

// Handle applies a batch of changed files (absolute paths).
func (s *Session) Handle(changed []string) Event {
	var project, env []string
	for _, p := range changed {
		base := filepath.Base(p)
		switch {
		case base == "tsv.config.json" || base == "tsv.package.json":
			project = append(project, base)
		case s.isEnvFile(p):
			env = append(env, base)
		}
	}
	switch {
	case len(project) > 0:
		return s.Restart(strings.Join(project, ", ") + " changed")
	case len(env) > 0:
		// ponytail: process.env is read through the host at each access, but a
		// program may have copied a value already; a restart is the only way
		// to be sure the whole program sees the new environment.
		return s.Restart(strings.Join(env, ", ") + " changed (the environment is read again)")
	}
	return s.Apply()
}

func (s *Session) isEnvFile(p string) bool {
	for _, f := range s.cfg.EnvFiles {
		if abs, err := filepath.Abs(f); err == nil && abs == p {
			return true
		}
	}
	return false
}

// Run starts the program and watches its files until ctx ends, then stops it.
func (s *Session) Run(ctx context.Context) error {
	s.Start()
	tick := time.NewTicker(s.cfg.Poll)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			name, _ := s.sig.Load().(string)
			if name == "" {
				name = "SIGTERM"
			}
			s.stopWith(name)
			return nil
		case now := <-tick.C:
			s.Poll(now)
		}
	}
}

// Poll is one watch step for a caller that drives the clock itself.
func (s *Session) Poll(now time.Time) *Event {
	changed := s.watch.Poll(now)
	if len(changed) == 0 {
		if s.autoChanged(now) {
			ev := s.Restart("a file matched by tsv.autoImport was added or removed")
			return &ev
		}
		return nil
	}
	ev := s.Handle(changed)
	return &ev
}

// Watched lists the files being polled, sorted.
func (s *Session) Watched() []string {
	out := make([]string, 0, len(s.watch.files))
	for p := range s.watch.files {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

// autoChanged reports whether the set of files tsv.autoImport matches is not
// the one the running build was made from.
func (s *Session) autoChanged(at time.Time) bool {
	// ponytail: the tree is walked at most every 250ms; inotify would be exact.
	if !s.autoOn || at.Sub(s.autoAt) < 250*time.Millisecond {
		return false
	}
	s.autoAt = at
	now, _, err := compiler.AutoImportFiles(s.cfg.Entry)
	return err == nil && strings.Join(now, "\n") != strings.Join(s.auto, "\n")
}
