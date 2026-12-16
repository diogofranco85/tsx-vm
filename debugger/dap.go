package debugger

import (
	"bufio"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/diogofranco85/tsx-vm/vm"
)

// The Debug Adapter Protocol, written by hand: Content-Length framing and JSON,
// no dependency. The server handles one request at a time on the reading
// goroutine; the program's stops come from the debugger's event stream and are
// forwarded by a second goroutine. Every write takes the same lock.

// Server is one DAP connection.
type Server struct {
	in  *bufio.Reader
	out io.Writer

	wmu sync.Mutex
	seq int

	sess    *Session
	bps     map[string][]vm.BreakAt
	pending map[string][]*vm.Breakpoint
	launch  launchArgs
	// Program is the file `tsv debug file.tsv` names; launch may override it.
	Program string
	// Perms are the --allow-* flags of the command line. They always win:
	// launch cannot raise them (its "allow" counts only when the command line
	// gave none and the connection is stdio, whose peer is whoever started us).
	Perms []string
	// Token, when set, must arrive first in an "authenticate" request: the TCP
	// mode, where any local process could otherwise connect.
	Token      string
	authed     bool
	authFailed bool
	first      bool // the first header line was read
	onAuth     func()
	started    bool
	done       chan struct{} // closed once the exited event went out
	doneOnce   sync.Once
}

type request struct {
	Seq       int             `json:"seq"`
	Command   string          `json:"command"`
	Arguments json.RawMessage `json:"arguments"`
}

type response struct {
	Seq        int             `json:"seq"`
	Type       string          `json:"type"`
	RequestSeq int             `json:"request_seq"`
	Success    bool            `json:"success"`
	Command    string          `json:"command"`
	Message    string          `json:"message,omitempty"`
	Body       json.RawMessage `json:"body,omitempty"`
}

type event struct {
	Seq   int             `json:"seq"`
	Type  string          `json:"type"`
	Event string          `json:"event"`
	Body  json.RawMessage `json:"body,omitempty"`
}

type launchArgs struct {
	Program      string   `json:"program"`
	Args         []string `json:"args"`
	StopOnEntry  bool     `json:"stopOnEntry"`
	VirtualClock bool     `json:"virtualClock"`
	Allow        []string `json:"allow"`
	// EvalTimeoutMs and EvalSteps bound each evaluate and breakpoint
	// condition; 0 is the default (1000 ms, 5M steps).
	EvalTimeoutMs int `json:"evalTimeoutMs"`
	EvalSteps     int `json:"evalSteps"`
}

// NewServer reads requests from in and writes responses and events to out.
func NewServer(in io.Reader, out io.Writer) *Server {
	return &Server{in: bufio.NewReader(in), out: out, bps: map[string][]vm.BreakAt{},
		pending: map[string][]*vm.Breakpoint{}, done: make(chan struct{})}
}

// errAuth ends a connection whose first request was not a valid token.
var errAuth = errors.New("authentication failed")

// ListenAndServe serves DAP over TCP on a loopback address. It prints a random
// token on log; a connection must send it first ({"command": "authenticate",
// "arguments": {"token": "..."}}) or it is closed and the next one is awaited.
func ListenAndServe(addr string, cfg Config, log io.Writer) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("tsv debug: %q is not a loopback address", addr)
	}
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return err
	}
	token := hex.EncodeToString(raw[:])
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	defer l.Close()
	fmt.Fprintf(log, "tsv debug: listening on %s\ntsv debug: token %s (send it first: authenticate request with arguments {\"token\": ...})\n", l.Addr(), token)
	for {
		c, err := l.Accept()
		if err != nil {
			return err
		}
		srv := NewServer(c, c)
		srv.Program, srv.Perms, srv.Token = cfg.Path, cfg.Perms, token
		c.SetReadDeadline(time.Now().Add(30 * time.Second))
		srv.onAuth = func() { c.SetReadDeadline(time.Time{}) }
		err = srv.Serve()
		c.Close()
		if srv.authed {
			return err
		}
	}
}

// Serve handles requests until the client disconnects or the input ends.
func (s *Server) Serve() error {
	defer func() {
		if s.sess != nil {
			s.sess.D.Terminate()
		}
	}()
	for {
		raw, err := s.read()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		var req request
		if err := json.Unmarshal(raw, &req); err != nil {
			// The framing is intact, so the session goes on.
			s.emit("output", outputBody{"stderr", fmt.Sprintf("malformed DAP message ignored: %v\n", err)})
			s.respond(request{Command: "unknown"}, nil, fmt.Errorf("malformed DAP message: %w", err))
			continue
		}
		if quit := s.handle(req); quit {
			if s.authFailed {
				return errAuth
			}
			return nil
		}
	}
}

// maxMessage bounds a message body, so a bad header cannot make the server
// allocate without limit.
const maxMessage = 16 << 20

// Header bounds (security P3): a client that has not authenticated yet
// could otherwise make ReadString buffer a line of any length.
const (
	maxHeaderLine  = 1 << 10 // one header line, bytes
	maxHeaderLines = 32      // header lines per message
)

// readHeaderLine reads one line of at most maxHeaderLine bytes.
func (s *Server) readHeaderLine() (string, error) {
	var b []byte
	for {
		frag, err := s.in.ReadSlice('\n')
		b = append(b, frag...)
		if len(b) > maxHeaderLine {
			return "", errors.New("DAP header line is over the 1 KiB limit")
		}
		if err == nil {
			return string(b), nil
		}
		if err != bufio.ErrBufferFull {
			return "", err
		}
	}
}

// read returns the body of the next message.
func (s *Server) read() ([]byte, error) {
	length := -1
	for n := 0; ; n++ {
		if n >= maxHeaderLines {
			return nil, errors.New("DAP message with too many header lines")
		}
		line, err := s.readHeaderLine()
		if err != nil {
			return nil, err
		}
		line = strings.TrimRight(line, "\r\n")
		if !s.first {
			// Anything else (an HTTP request, say) is not a DAP client.
			if !strings.HasPrefix(line, "Content-Length:") {
				return nil, errors.New("not a DAP client: the first line must be a Content-Length header")
			}
			s.first = true
		}
		if line == "" {
			break
		}
		if v, ok := strings.CutPrefix(line, "Content-Length:"); ok {
			if length, err = strconv.Atoi(strings.TrimSpace(v)); err != nil || length < 0 {
				length = -1
				return nil, fmt.Errorf("bad Content-Length %q", v)
			}
		}
	}
	if length < 0 {
		return nil, errors.New("DAP message without Content-Length")
	}
	if length > maxMessage {
		return nil, fmt.Errorf("DAP message of %d bytes is over the %d byte limit", length, maxMessage)
	}
	buf := make([]byte, length)
	_, err := io.ReadFull(s.in, buf)
	return buf, err
}

func (s *Server) write(v any) {
	data, err := json.Marshal(v)
	if err != nil {
		return
	}
	s.wmu.Lock()
	defer s.wmu.Unlock()
	fmt.Fprintf(s.out, "Content-Length: %d\r\n\r\n", len(data))
	s.out.Write(data)
}

func (s *Server) nextSeq() int {
	s.seq++
	return s.seq
}

func (s *Server) respond(req request, body any, err error) {
	s.wmu.Lock()
	seq := s.nextSeq()
	s.wmu.Unlock()
	r := response{Seq: seq, Type: "response", RequestSeq: req.Seq, Command: req.Command, Success: err == nil}
	if err != nil {
		r.Message = err.Error()
	} else if body != nil {
		r.Body, _ = json.Marshal(body)
	}
	s.write(r)
}

func (s *Server) emit(name string, body any) {
	s.wmu.Lock()
	seq := s.nextSeq()
	s.wmu.Unlock()
	e := event{Seq: seq, Type: "event", Event: name}
	if body != nil {
		e.Body, _ = json.Marshal(body)
	}
	s.write(e)
}

type outputBody struct {
	Category string `json:"category"`
	Output   string `json:"output"`
}

// eventWriter turns what the program prints into output events.
type eventWriter struct {
	s        *Server
	category string
}

func (w eventWriter) Write(p []byte) (int, error) {
	w.s.emit("output", outputBody{w.category, string(p)})
	return len(p), nil
}

type sourceBody struct {
	Name        string `json:"name,omitempty"`
	Path        string `json:"path,omitempty"`
	PresentHint string `json:"presentationHint,omitempty"`
}

type frameBody struct {
	ID     int         `json:"id"`
	Name   string      `json:"name"`
	Source *sourceBody `json:"source,omitempty"`
	Line   int         `json:"line"`
	Column int         `json:"column"`
	Hint   string      `json:"presentationHint,omitempty"`
}

type varBody struct {
	Name  string `json:"name"`
	Value string `json:"value"`
	Type  string `json:"type,omitempty"`
	Ref   int    `json:"variablesReference"`
}

type bpBody struct {
	ID       int    `json:"id"`
	Verified bool   `json:"verified"`
	Line     int    `json:"line"`
	Message  string `json:"message,omitempty"`
}

func varsOf(vs []vm.Var) []varBody {
	out := make([]varBody, len(vs))
	for i, v := range vs {
		out[i] = varBody{v.Name, v.Value, v.Type, v.Ref}
	}
	return out
}

var errNoSession = errors.New("no program: send launch first")

func (s *Server) args(req request, into any) error {
	if len(req.Arguments) == 0 {
		return nil
	}
	return json.Unmarshal(req.Arguments, into)
}

// handle runs one request; it reports whether the connection is over.
func (s *Server) handle(req request) (quit bool) {
	if s.Token != "" && !s.authed {
		var a struct {
			Token string `json:"token"`
		}
		s.args(req, &a)
		if req.Command != "authenticate" || subtle.ConstantTimeCompare([]byte(a.Token), []byte(s.Token)) != 1 {
			s.respond(req, nil, errors.New("authenticate first with the token tsv debug printed"))
			s.authFailed = true
			return true
		}
		s.authed = true
		if s.onAuth != nil {
			s.onAuth()
		}
		s.respond(req, nil, nil)
		return false
	}
	switch req.Command {
	case "initialize":
		s.respond(req, map[string]any{
			"supportsConfigurationDoneRequest":  true,
			"supportsConditionalBreakpoints":    true,
			"supportsHitConditionalBreakpoints": true,
			"supportsEvaluateForHovers":         true,
			"supportsTerminateRequest":          true,
			"supportsSetVariable":               false,
			"supportsStepBack":                  false,
			"supportsExceptionInfoRequest":      false,
			"exceptionBreakpointFilters": []map[string]any{
				{"filter": "all", "label": "All Exceptions", "default": false},
				{"filter": "uncaught", "label": "Uncaught Exceptions", "default": true},
			},
		}, nil)
		return false
	case "launch":
		s.launchProgram(req)
		return false
	case "disconnect", "terminate":
		if s.sess != nil {
			s.sess.D.Terminate()
		}
		s.respond(req, nil, nil)
		return req.Command == "disconnect"
	}
	if s.sess == nil {
		s.respond(req, nil, errNoSession)
		return false
	}
	d := s.sess.D
	switch req.Command {
	case "setBreakpoints":
		s.setBreakpoints(req)
	case "setExceptionBreakpoints":
		var a struct {
			Filters []string `json:"filters"`
		}
		err := s.args(req, &a)
		mode := vm.ExceptNone
		for _, f := range a.Filters {
			switch {
			case f == "all":
				mode = vm.ExceptAll
			case f == "uncaught" && mode == vm.ExceptNone:
				mode = vm.ExceptUncaught
			}
		}
		d.SetExceptionMode(mode)
		s.respond(req, nil, err)
	case "configurationDone":
		if !s.started {
			s.started = true
			d.Start()
			go s.forward()
		}
		s.respond(req, nil, nil)
	case "threads":
		type thread struct {
			ID   int    `json:"id"`
			Name string `json:"name"`
		}
		if d.Exited() {
			s.respond(req, nil, errors.New("the program has exited"))
			return false
		}
		ts := []thread{}
		for _, t := range d.Threads() {
			ts = append(ts, thread{t.ID, t.Name})
		}
		s.respond(req, map[string][]thread{"threads": ts}, nil)
	case "stackTrace":
		s.stackTrace(req)
	case "scopes":
		var a struct {
			FrameID int `json:"frameId"`
		}
		if err := s.args(req, &a); err != nil {
			s.respond(req, nil, err)
			return false
		}
		scopes, err := d.Scopes(a.FrameID)
		type scope struct {
			Name string `json:"name"`
			Ref  int    `json:"variablesReference"`
		}
		var out []scope
		for _, sc := range scopes {
			out = append(out, scope{sc.Name, sc.Ref})
		}
		s.respond(req, map[string][]scope{"scopes": out}, err)
	case "variables":
		var a struct {
			Ref   int `json:"variablesReference"`
			Start int `json:"start"`
			Count int `json:"count"`
		}
		if err := s.args(req, &a); err != nil {
			s.respond(req, nil, err)
			return false
		}
		vars, err := d.Variables(a.Ref, a.Start, a.Count)
		s.respond(req, map[string][]varBody{"variables": varsOf(vars)}, err)
	case "evaluate":
		var a struct {
			Expr    string `json:"expression"`
			FrameID *int   `json:"frameId"`
		}
		if err := s.args(req, &a); err != nil {
			s.respond(req, nil, err)
			return false
		}
		if a.FrameID == nil {
			s.respond(req, nil, errors.New("evaluate needs a frame: stop the program first"))
			return false
		}
		v, err := s.sess.Eval(*a.FrameID, a.Expr)
		s.respond(req, map[string]any{"result": v.Value, "type": v.Type, "variablesReference": v.Ref}, err)
	case "continue", "next", "stepIn", "stepOut":
		s.resume(req)
	case "pause":
		d.Pause()
		s.respond(req, nil, nil)
	default:
		s.respond(req, nil, fmt.Errorf("unsupported request %q", req.Command))
	}
	return false
}

func (s *Server) launchProgram(req request) {
	if s.sess != nil {
		s.respond(req, nil, errors.New("a program is already launched"))
		return
	}
	if err := s.args(req, &s.launch); err != nil {
		s.respond(req, nil, err)
		return
	}
	// The command line's program and permissions win over the client's.
	if s.Program != "" {
		s.launch.Program = s.Program
	}
	if len(s.Perms) > 0 || s.Token != "" {
		s.launch.Allow = s.Perms
	}
	if s.launch.Program == "" {
		s.respond(req, nil, errors.New("launch needs a \"program\": the .tsv file to debug"))
		return
	}
	sess, err := NewSession(Config{Path: s.launch.Program, Args: s.launch.Args, Perms: s.launch.Allow,
		StopOnEntry: s.launch.StopOnEntry, VirtualClock: s.launch.VirtualClock,
		EvalLimits: vm.EvalLimits{Hits: s.launch.EvalSteps, Timeout: time.Duration(s.launch.EvalTimeoutMs) * time.Millisecond}},
		eventWriter{s, "stdout"}, eventWriter{s, "stderr"})
	if err != nil {
		s.respond(req, nil, err)
		return
	}
	s.sess = sess
	s.respond(req, nil, nil)
	s.emit("initialized", nil)
}

func (s *Server) setBreakpoints(req request) {
	var a struct {
		Source      sourceBody `json:"source"`
		Breakpoints []struct {
			Line      int    `json:"line"`
			Condition string `json:"condition"`
			HitCond   string `json:"hitCondition"`
		} `json:"breakpoints"`
	}
	if err := s.args(req, &a); err != nil {
		s.respond(req, nil, err)
		return
	}
	d := s.sess.D
	var out []bpBody
	file, known := d.ResolvePath(a.Source.Path)
	if !known {
		for _, b := range a.Breakpoints {
			out = append(out, bpBody{Line: b.Line, Message: "this file is not part of the program"})
		}
		s.respond(req, map[string][]bpBody{"breakpoints": out}, nil)
		return
	}
	var at []vm.BreakAt
	bad := map[int]string{}
	for _, b := range a.Breakpoints {
		hits := 0
		if h := strings.TrimSpace(b.HitCond); h != "" {
			var err error
			if hits, err = strconv.Atoi(h); err != nil || hits < 1 {
				hits, bad[len(at)] = 0, fmt.Sprintf("invalid hitCondition %q: give a positive number", h)
			}
		}
		at = append(at, vm.BreakAt{Line: b.Line, Cond: b.Condition, HitCount: hits})
	}
	for i, bp := range d.SetBreakpoints(file, at) {
		bb := bpBody{ID: bp.ID, Verified: bp.Verified, Line: bp.Line}
		if msg := bad[i]; msg != "" {
			bb.Verified, bb.Message = false, msg
		}
		out = append(out, bb)
	}
	s.respond(req, map[string][]bpBody{"breakpoints": out}, nil)
}

func (s *Server) stackTrace(req request) {
	var a struct {
		Thread int `json:"threadId"`
		Start  int `json:"startFrame"`
		Levels int `json:"levels"`
	}
	if err := s.args(req, &a); err != nil {
		s.respond(req, nil, err)
		return
	}
	frames, err := s.sess.D.Stack(a.Thread)
	if err != nil {
		s.respond(req, nil, err)
		return
	}
	total := len(frames)
	if a.Start > len(frames) {
		a.Start = len(frames)
	}
	frames = frames[a.Start:]
	if a.Levels > 0 && a.Levels < len(frames) {
		frames = frames[:a.Levels]
	}
	out := []frameBody{}
	for _, f := range frames {
		fb := frameBody{ID: f.ID, Name: f.Name, Line: f.Line, Column: max(1, f.Col)}
		if f.File != "" && !f.Library {
			path := s.sess.D.SourcePath(f.File)
			fb.Source = &sourceBody{Name: f.File, Path: path}
		} else {
			fb.Hint = "subtle"
		}
		if f.Async {
			fb.Name = "async " + fb.Name
		}
		out = append(out, fb)
	}
	s.respond(req, map[string]any{"stackFrames": out, "totalFrames": total}, err)
}

func (s *Server) resume(req request) {
	var a struct {
		Thread int `json:"threadId"`
	}
	if err := s.args(req, &a); err != nil {
		s.respond(req, nil, err)
		return
	}
	mode := map[string]vm.StepMode{"continue": vm.Continue, "next": vm.StepOver, "stepIn": vm.StepInto, "stepOut": vm.StepOut}[req.Command]
	if a.Thread == 0 {
		if st, ok := s.sess.D.Stopped(); ok {
			a.Thread = st.Thread
		}
	}
	err := s.sess.D.Resume(mode, a.Thread)
	var body any
	if req.Command == "continue" {
		body = map[string]bool{"allThreadsContinued": true}
	}
	s.respond(req, body, err)
	if err == nil {
		s.emit("continued", map[string]any{"threadId": a.Thread, "allThreadsContinued": true})
	}
}

// forward turns the debugger's stops and exit into events.
func (s *Server) forward() {
	for ev := range s.sess.D.Events() {
		if ev.Stop != nil {
			st := ev.Stop
			reason := map[string]string{"entry": "entry", "breakpoint": "breakpoint", "step": "step",
				"exception": "exception", "pause": "pause"}[st.Reason]
			body := map[string]any{"reason": reason, "threadId": st.Thread, "allThreadsStopped": true}
			if st.Text != "" {
				body["text"] = st.Text
				body["description"] = "Paused on exception"
			}
			if len(st.BPs) > 0 {
				body["hitBreakpointIds"] = st.BPs
			}
			if st.Notice != "" {
				s.emit("output", outputBody{"stderr", st.Notice})
			}
			s.emit("stopped", body)
			continue
		}
		if ev.Exit.Err != nil {
			s.emit("output", outputBody{"stderr", ev.Exit.Err.Error() + "\n"})
		}
		s.emit("exited", map[string]int{"exitCode": ev.Exit.Code})
		s.emit("terminated", nil)
		s.doneOnce.Do(func() { close(s.done) })
		return
	}
}

// Done is closed once the exited and terminated events have been sent.
func (s *Server) Done() <-chan struct{} { return s.done }
