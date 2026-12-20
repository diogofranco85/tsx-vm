// Package lsp is `tsv lsp` (stage 26b, spec/lsp.md): a Language Server over
// stdio with JSON-RPC 2.0 and Content-Length framing, written with encoding/json
// only. It answers with the real compiler: the loader and resolver of stage 17
// and the checker, never touching the network.
package lsp

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/diogofranco85/tsx-vm/compiler"
)

// maxMessage bounds a message body, so a bad header cannot make the server
// allocate without limit.
const maxMessage = 64 << 20

// Server is one client connection.
type Server struct {
	in   *bufio.Reader
	out  io.Writer
	logw io.Writer

	wmu sync.Mutex

	initialized, shutdown bool
	// docs are the open buffers by URI: they shadow the disk when compiling.
	docs map[string]*document
	// published is the set of URIs the client holds diagnostics for.
	published map[string]bool
	// Build carries the import policy of the project (stage 26a); the zero
	// value reads it from the manifest.
	Build compiler.BuildOptions
}

type document struct {
	path    string
	text    string
	version int
	// analysis is cached for the current text and the buffers it was built from.
	analysis *compiler.Analysis
}

// New reads requests from in and writes responses and notifications to out.
// log, when not nil, receives one line per internal problem.
func New(in io.Reader, out io.Writer, log io.Writer) *Server {
	return &Server{in: bufio.NewReader(in), out: out, logw: log,
		docs: map[string]*document{}, published: map[string]bool{},
		Build: compiler.BuildOptions{AllowDev: true}}
}

func (s *Server) logf(format string, args ...any) {
	if s.logw != nil {
		fmt.Fprintf(s.logw, "tsv lsp: "+format+"\n", args...)
	}
}

// Serve handles messages until `exit` or the end of the input. It returns the
// exit code the process should end with: 0 after a `shutdown`, else 1.
func (s *Server) Serve() int {
	for {
		raw, err := readMessage(s.in)
		if err != nil {
			if !errors.Is(err, io.EOF) {
				s.logf("%v", err)
			}
			return 1
		}
		var msg message
		if err := json.Unmarshal(raw, &msg); err != nil {
			s.reply(nil, nil, &respError{codeParse, "parse error: " + err.Error()})
			continue
		}
		if msg.Method == "exit" {
			if s.shutdown {
				return 0
			}
			return 1
		}
		s.dispatch(&msg)
	}
}

// readMessage returns the body of the next framed message.
func readMessage(r *bufio.Reader) ([]byte, error) {
	length := -1
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			break
		}
		name, value, ok := strings.Cut(line, ":")
		if ok && strings.EqualFold(name, "Content-Length") {
			if length, err = strconv.Atoi(strings.TrimSpace(value)); err != nil || length < 0 {
				return nil, fmt.Errorf("bad Content-Length %q", value)
			}
		}
	}
	if length < 0 {
		return nil, errors.New("message without Content-Length")
	}
	if length > maxMessage {
		return nil, fmt.Errorf("message of %d bytes is over the %d byte limit", length, maxMessage)
	}
	buf := make([]byte, length)
	if _, err := io.ReadFull(r, buf); err != nil {
		return nil, err
	}
	return buf, nil
}

func (s *Server) write(m message) {
	m.JSONRPC = "2.0"
	data, err := json.Marshal(m)
	if err != nil {
		s.logf("cannot encode a message: %v", err)
		return
	}
	s.wmu.Lock()
	defer s.wmu.Unlock()
	fmt.Fprintf(s.out, "Content-Length: %d\r\n\r\n", len(data))
	s.out.Write(data)
}

// reply answers a request; id is nil for a message that had none.
func (s *Server) reply(id json.RawMessage, result any, e *respError) {
	m := message{ID: id, Error: e}
	if len(id) == 0 {
		m.ID = json.RawMessage("null")
	}
	if e == nil {
		data, err := json.Marshal(result)
		if err != nil {
			m.Error = &respError{codeInternal, "cannot encode the result: " + err.Error()}
		} else {
			m.Result = data
		}
	}
	s.write(m)
}

func (s *Server) notify(method string, params any) {
	data, err := json.Marshal(params)
	if err != nil {
		return
	}
	s.write(message{Method: method, Params: data})
}

// dispatch handles one message; a panic in a handler answers an error and
// never ends the server.
func (s *Server) dispatch(msg *message) {
	isRequest := len(msg.ID) > 0 && msg.Method != ""
	defer func() {
		if r := recover(); r != nil {
			s.logf("%s: internal error: %v", msg.Method, r)
			if isRequest {
				s.reply(msg.ID, nil, &respError{codeInternal, fmt.Sprintf("internal error in %s: %v", msg.Method, r)})
			}
		}
	}()
	if msg.Method == "" { // a response to a request of ours: none are sent
		return
	}
	if !s.initialized && msg.Method != "initialize" {
		if isRequest {
			s.reply(msg.ID, nil, &respError{codeNotInitialized, "the server is not initialized"})
		}
		return
	}
	if s.shutdown && isRequest {
		s.reply(msg.ID, nil, &respError{codeInvalidRequest, "the server is shutting down"})
		return
	}
	result, err := s.handle(msg)
	if !isRequest {
		return
	}
	if err != nil {
		s.reply(msg.ID, nil, err)
		return
	}
	s.reply(msg.ID, result, nil)
}

func decode[T any](raw json.RawMessage) (T, *respError) {
	var v T
	if err := json.Unmarshal(raw, &v); err != nil {
		return v, &respError{codeInvalidParams, "invalid params: " + err.Error()}
	}
	return v, nil
}

func (s *Server) handle(msg *message) (any, *respError) {
	switch msg.Method {
	case "initialize":
		s.initialized = true
		return initializeResult{
			Capabilities: serverCapabilities{TextDocumentSync: 1, HoverProvider: true, DefinitionProvider: true,
				DocumentSymbolProvider: true, CompletionProvider: completionOptions{TriggerCharacters: []string{"."}},
				SignatureHelpProvider: completionOptions{TriggerCharacters: []string{"(", ","}}},
			ServerInfo: serverInfo{Name: "tsv lsp", Version: "0.1.0"},
		}, nil
	case "initialized", "$/cancelRequest", "$/setTrace", "workspace/didChangeConfiguration", "workspace/didChangeWatchedFiles":
		return nil, nil
	case "shutdown":
		s.shutdown = true
		return nil, nil
	case "textDocument/didOpen":
		p, err := decode[didOpenParams](msg.Params)
		if err != nil {
			s.logf("didOpen: %s", err.Message)
			return nil, nil
		}
		s.open(p.TextDocument)
		return nil, nil
	case "textDocument/didChange":
		p, err := decode[didChangeParams](msg.Params)
		if err != nil || len(p.ContentChanges) == 0 {
			return nil, nil
		}
		s.change(p.TextDocument.URI, p.TextDocument.Version, p.ContentChanges[len(p.ContentChanges)-1].Text)
		return nil, nil
	case "textDocument/didClose":
		p, err := decode[didCloseParams](msg.Params)
		if err != nil {
			return nil, nil
		}
		s.close(p.TextDocument.URI)
		return nil, nil
	case "textDocument/hover":
		return s.hover(msg.Params)
	case "textDocument/definition":
		return s.definition(msg.Params)
	case "textDocument/signatureHelp":
		return s.signatureHelp(msg.Params)
	case "textDocument/completion":
		return s.completion(msg.Params)
	case "textDocument/documentSymbol":
		return s.symbols(msg.Params)
	}
	return nil, &respError{codeMethodNotFound, "method not found: " + msg.Method}
}

// --- documents and diagnostics ---

func (s *Server) open(item textDocumentItem) {
	path, ok := uriToPath(item.URI)
	if !ok {
		return
	}
	s.docs[item.URI] = &document{path: path, text: item.Text, version: item.Version}
	s.refresh(item.URI)
}

func (s *Server) change(uri string, version int, text string) {
	d := s.docs[uri]
	if d == nil {
		return
	}
	d.text, d.version, d.analysis = text, version, nil
	s.refresh(uri)
}

func (s *Server) close(uri string) {
	delete(s.docs, uri)
	if s.published[uri] {
		delete(s.published, uri)
		s.notify("textDocument/publishDiagnostics", publishDiagnosticsParams{URI: uri, Diagnostics: []diagnostic{}})
	}
	s.refreshAll(uri) // what imported it now reads the disk
}

// refresh analyzes uri and publishes its diagnostics, then does the same for
// every other open document that imports it.
func (s *Server) refresh(uri string) {
	s.publish(uri)
	s.refreshAll(uri)
}

func (s *Server) refreshAll(changed string) {
	d := s.docs[changed]
	path, _ := uriToPath(changed)
	if d != nil {
		path = d.path
	}
	for _, uri := range s.uris() {
		if uri == changed {
			continue
		}
		o := s.docs[uri]
		o.analysis = nil
		if a := s.analysis(uri); a != nil && containsPath(a.Deps(), path) {
			s.publish(uri)
		}
	}
}

func containsPath(l []string, p string) bool {
	for _, x := range l {
		if x == p {
			return true
		}
	}
	return false
}

func (s *Server) uris() []string {
	out := make([]string, 0, len(s.docs))
	for u := range s.docs {
		out = append(out, u)
	}
	sort.Strings(out)
	return out
}

// read serves the open buffers over the disk.
func (s *Server) read(path string) ([]byte, error) {
	for _, d := range s.docs {
		if d.path == path {
			return []byte(d.text), nil
		}
	}
	return os.ReadFile(path)
}

// analysis is the analysis of an open document, cached until it changes.
func (s *Server) analysis(uri string) *compiler.Analysis {
	d := s.docs[uri]
	if d == nil {
		return nil
	}
	if d.analysis == nil {
		d.analysis = compiler.Analyze(d.path, d.text, s.read, s.Build)
	}
	return d.analysis
}

func (s *Server) publish(uri string) {
	a := s.analysis(uri)
	d := s.docs[uri]
	if a == nil || d == nil {
		return
	}
	diags := []diagnostic{}
	if dg, ok := a.Diagnostic(); ok {
		diags = append(diags, diagnostic{Severity: 1, Source: "tsv", Message: dg.Message,
			Range: toRange(d.text, dg.Line, dg.Col, dg.Line, dg.EndCol)})
	}
	for _, dp := range a.Deprecations() {
		diags = append(diags, diagnostic{Severity: 4, Source: "tsv", Message: dp.Message, Tags: []int{2},
			Range: toRange(d.text, dp.Line, dp.Col, dp.Line, dp.EndCol)})
	}
	for _, dp := range a.DocDiagnostics() {
		diags = append(diags, diagnostic{Severity: 4, Source: "tsv", Message: dp.Message,
			Range: toRange(d.text, dp.Line, dp.Col, dp.Line, dp.EndCol)})
	}
	s.published[uri] = true
	v := d.version
	s.notify("textDocument/publishDiagnostics", publishDiagnosticsParams{URI: uri, Version: &v, Diagnostics: diags})
}

// --- positions ---

// toRange converts 1-based line and rune columns to an LSP range, whose
// characters are UTF-16 code units.
func toRange(text string, l1, c1, l2, c2 int) lspRange {
	return lspRange{
		Start: position{l1 - 1, utf16Col(text, l1, c1)},
		End:   position{l2 - 1, utf16Col(text, l2, c2)},
	}
}

func lineOf(text string, line int) string {
	for n, l := range strings.Split(text, "\n") {
		if n+1 == line {
			return strings.TrimRight(l, "\r")
		}
	}
	return ""
}

// units16 is the number of UTF-16 code units of r.
func units16(r rune) int {
	if r >= 0x10000 {
		return 2
	}
	return 1
}

// utf16Col is the UTF-16 offset of the 1-based rune column col of the line.
func utf16Col(text string, line, col int) int {
	n, i := 0, 1
	for _, r := range lineOf(text, line) {
		if i >= col {
			break
		}
		n += units16(r)
		i++
	}
	if i < col { // past the end of the line
		n += col - i
	}
	return n
}

// runeCol is the 1-based rune column of the UTF-16 offset of a position.
func runeCol(text string, p position) (line, col int) {
	units, col := 0, 1
	for _, r := range lineOf(text, p.Line+1) {
		if units >= p.Character {
			break
		}
		units += units16(r)
		col++
	}
	if units < p.Character {
		col += p.Character - units
	}
	return p.Line + 1, col
}

// --- paths ---

func uriToPath(uri string) (string, bool) {
	u, err := url.Parse(uri)
	if err != nil || u.Scheme != "file" {
		return "", false
	}
	p := u.Path
	if len(p) > 2 && p[0] == '/' && p[2] == ':' { // file:///c:/x on Windows
		p = p[1:]
	}
	return filepath.FromSlash(p), true
}

func pathToURI(path string) string {
	p := filepath.ToSlash(path)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return (&url.URL{Scheme: "file", Path: p}).String()
}

// --- requests ---

func (s *Server) doc(raw json.RawMessage) (*document, *compiler.Analysis, position, *respError) {
	p, err := decode[positionParams](raw)
	if err != nil {
		return nil, nil, position{}, err
	}
	d := s.docs[p.TextDocument.URI]
	if d == nil {
		return nil, nil, position{}, &respError{codeInvalidParams, "the document is not open: " + p.TextDocument.URI}
	}
	return d, s.analysis(p.TextDocument.URI), p.Position, nil
}

func (s *Server) hover(raw json.RawMessage) (any, *respError) {
	d, a, pos, err := s.doc(raw)
	if err != nil {
		return nil, err
	}
	line, col := runeCol(d.text, pos)
	h, ok := a.Hover(line, col)
	if !ok {
		return nil, nil
	}
	r := toRange(d.text, h.Line, h.Col, h.Line, h.EndCol)
	text := "```tsv\n" + h.Text + "\n```"
	if h.Doc != "" {
		text += "\n\n---\n\n" + h.Doc
	}
	return hover{Contents: markupContent{Kind: "markdown", Value: text}, Range: &r}, nil
}

func (s *Server) definition(raw json.RawMessage) (any, *respError) {
	d, a, pos, err := s.doc(raw)
	if err != nil {
		return nil, err
	}
	line, col := runeCol(d.text, pos)
	loc, ok := a.Definition(line, col)
	if !ok {
		return nil, nil
	}
	text := d.text
	if loc.Path != d.path {
		b, rerr := s.read(loc.Path)
		if rerr != nil {
			return nil, nil
		}
		text = string(b)
	}
	return location{URI: pathToURI(loc.Path), Range: toRange(text, loc.Line, loc.Col, loc.Line, loc.Col+loc.Len)}, nil
}

func (s *Server) completion(raw json.RawMessage) (any, *respError) {
	p, err := decode[positionParams](raw)
	if err != nil {
		return nil, err
	}
	d := s.docs[p.TextDocument.URI]
	if d == nil {
		return nil, &respError{codeInvalidParams, "the document is not open: " + p.TextDocument.URI}
	}
	line, col := runeCol(d.text, p.Position)
	items := compiler.Complete(d.path, d.text, line, col, s.read, s.Build)
	out := completionList{Items: make([]completionItem, 0, len(items))}
	for _, c := range items {
		kind := completionKinds[c.Kind]
		if kind == 0 {
			kind = 1
		}
		it := completionItem{Label: c.Label, Kind: kind, Detail: c.Detail}
		if c.Doc != "" {
			it.Documentation = &markupContent{Kind: "markdown", Value: c.Doc}
		}
		if c.Deprecated {
			it.Tags = []int{1}
		}
		out.Items = append(out.Items, it)
	}
	return out, nil
}

func (s *Server) signatureHelp(raw json.RawMessage) (any, *respError) {
	p, err := decode[positionParams](raw)
	if err != nil {
		return nil, err
	}
	d := s.docs[p.TextDocument.URI]
	if d == nil {
		return nil, &respError{codeInvalidParams, "the document is not open: " + p.TextDocument.URI}
	}
	line, col := runeCol(d.text, p.Position)
	info, ok := compiler.SignatureHelp(d.path, d.text, line, col, s.read, s.Build)
	if !ok {
		return nil, nil
	}
	sig := signatureInformation{Label: info.Label, Parameters: []parameterInformation{}, ActiveParameter: info.Active}
	if info.Doc != "" {
		sig.Documentation = &markupContent{Kind: "markdown", Value: info.Doc}
	}
	for _, pi := range info.Params {
		x := parameterInformation{Label: pi.Label}
		if pi.Doc != "" {
			x.Documentation = &markupContent{Kind: "markdown", Value: pi.Doc}
		}
		sig.Parameters = append(sig.Parameters, x)
	}
	return signatureHelp{Signatures: []signatureInformation{sig}, ActiveParameter: info.Active}, nil
}

func (s *Server) symbols(raw json.RawMessage) (any, *respError) {
	p, err := decode[documentParams](raw)
	if err != nil {
		return nil, err
	}
	d := s.docs[p.TextDocument.URI]
	if d == nil {
		return nil, &respError{codeInvalidParams, "the document is not open: " + p.TextDocument.URI}
	}
	a := s.analysis(p.TextDocument.URI)
	var conv func(syms []compiler.Symbol) []documentSymbol
	conv = func(syms []compiler.Symbol) []documentSymbol {
		out := make([]documentSymbol, 0, len(syms))
		for _, y := range syms {
			r := toRange(d.text, y.Line, y.Col, y.Line, y.Col+y.Len)
			kind := symbolKinds[y.Kind]
			if kind == 0 {
				kind = 13
			}
			out = append(out, documentSymbol{Name: y.Name, Detail: y.Detail, Kind: kind, Range: r, SelectionRange: r, Children: conv(y.Children)})
		}
		return out
	}
	return conv(a.Symbols()), nil
}
