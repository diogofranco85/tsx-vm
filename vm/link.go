package vm

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

// Linking a compiled library into a program (stage 39b, spec/bytecode.md
// "Compiled libraries"). The compiler generated the consumer from the
// library's .d.tsv, so every declared function, method and class is a stub:
// a Function or TypeInfo whose Stub names the library. Link appends the
// library's tables to the program's with every index rewritten, puts each
// exported function's code into its stub's slot (so the calls the consumer
// already emitted stay valid) and checks every declaration against what it
// found. The result is one program; Verify then proves the whole of it.

// InitStub is the name of the stub of a library's own top-level code: the
// compiler appends `declare function $init(): void; $init();` to the
// library's declarations.
const InitStub = "$init"

// LinkError is a declaration of the library's .d.tsv that the bytecode does
// not match: the compiler reports it at the declaration (Name is the function,
// `Class.method` or class).
type LinkError struct {
	Name  string
	Class bool
	Var   bool
	Msg   string
}

func (e *LinkError) Error() string { return e.Msg }

// linker holds the index maps from the library's tables to the program's.
type linker struct {
	dst, lib *Program
	id       string
	files    []uint32
	consts   []uint32
	types    []uint32
	vts      []uint32
	funcs    []uint32
	globals  []uint32
	natives  []uint32
	fresh    []bool         // lib type -> appended, not matched or merged into an existing one
	stubbed  []bool         // lib type -> the stub of an exported class
	checks   map[int]string // unit mode: lib type -> layout digest of its stub
	vtIdx    map[string]uint32
	// fileAt, constAt and nativeAt are the dedup maps of the program's
	// tables. LinkUnits keeps them across units (rebuilding them from the
	// program on every call is quadratic); Link leaves them nil.
	fileAt, constAt, nativeAt map[string]uint32
	units                     bool // the library is a unit: JSON schemas are renumbered
	canon                     bool // fingerprints list a union's members in text order
}

// Link merges lib into p; id is the Stub every declaration of lib carries.
func (p *Program) Link(lib *Library, id string) (err error) {
	// A crafted .tsvl can hold tables the loader's checks do not relate to
	// each other (UnmarshalLibrary runs validateLinkable); whatever slips through is an error,
	// never a crash of the compiler.
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("linking library %s: malformed library (%v)", lib.Name, r)
		}
	}()
	l := &linker{dst: p, lib: lib.Prog, id: id}
	p.Flags &^= FlagLibrary // the linked program is a program, whatever it was built from
	if err := l.run(lib); err != nil {
		if _, ok := err.(*LinkError); ok {
			return err
		}
		return fmt.Errorf("linking library %s: %w", lib.Name, err)
	}
	return nil
}

func (l *linker) run(lib *Library) error {
	l.mapFiles()
	if err := l.mapTypes(lib); err != nil {
		return err
	}
	if err := l.mapConsts(); err != nil {
		return err
	}
	l.mapVTypes()
	if err := l.fixTypes(); err != nil {
		return err
	}
	if err := l.mapFuncs(lib); err != nil {
		return err
	}
	if err := l.mapGlobals(lib); err != nil {
		return err
	}
	if err := l.mapNatives(); err != nil {
		return err
	}
	if err := l.copyFuncs(); err != nil {
		return err
	}
	l.copyMeta()
	return nil
}

func (l *linker) mapFiles() {
	at := l.fileAt
	if at == nil {
		at = map[string]uint32{}
		for i, f := range l.dst.Files {
			if _, dup := at[f]; !dup {
				at[f] = uint32(i)
			}
		}
	}
	l.files = make([]uint32, max(len(l.lib.Files), 1)) // entry 0 is the prelude's, even with no table
	for i, f := range l.lib.Files {
		if i == 0 {
			continue
		}
		j, ok := at[f]
		if !ok {
			j = uint32(len(l.dst.Files))
			l.dst.Files = append(l.dst.Files, f)
			at[f] = j
		}
		l.files[i] = j
	}
}

// libClassBits marks a number constant of a library that is a class's type
// index: a signaling NaN whose payload is the index. No program computes one.
const libClassBits = 0x7FF4_0000_0000_0000

// LibClassMark is the constant a library build writes for the class with type
// index idx; Link replaces it with the index in the linked program.
func LibClassMark(idx uint32) float64 { return math.Float64frombits(libClassBits | uint64(idx)) }

func constKey(c Constant) string {
	switch c.Kind {
	case ConstNumber:
		return fmt.Sprintf("n%x", math.Float64bits(c.Num))
	case ConstI32:
		return "i" + strconv.Itoa(int(c.I32))
	case ConstI64:
		return "l" + strconv.FormatInt(c.I64, 10)
	}
	return fmt.Sprintf("%d%s", c.Kind, c.Str)
}

func (l *linker) mapConsts() error {
	at := l.constAt
	if at == nil {
		at = map[string]uint32{}
		for i, c := range l.dst.Constants {
			if _, dup := at[constKey(c)]; !dup {
				at[constKey(c)] = uint32(i)
			}
		}
	}
	l.consts = make([]uint32, len(l.lib.Constants))
	for i, c := range l.lib.Constants {
		if c.Kind == ConstNumber && math.Float64bits(c.Num)&^0xFFFF_FFFF == libClassBits {
			t := uint32(math.Float64bits(c.Num))
			if int(t) >= len(l.types) {
				return fmt.Errorf("a class marker names the type %d, which does not exist", t)
			}
			c = Constant{Kind: ConstNumber, Num: float64(l.types[t])}
		}
		if l.units && c.Kind == ConstString && isMarkedSchema(c.Str) {
			var good bool
			if c.Str, good = renumberSchema(c.Str, table(l.types), false); !good {
				return fmt.Errorf("a JSON schema names a type that does not exist")
			}
		}
		j, ok := at[constKey(c)]
		if !ok {
			j = uint32(len(l.dst.Constants))
			l.dst.Constants = append(l.dst.Constants, c)
			at[constKey(c)] = j
		}
		l.consts[i] = j
	}
	return nil
}

// stdFile reports whether a source file name is the standard library's.
func stdFile(name string) bool {
	return strings.HasPrefix(name, "@std/") || strings.HasPrefix(name, "<prelude:")
}

// shape is what two entries of the type table must share to be one type:
// layout, not behaviour.
func shape(t TypeInfo) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%d/%d/%d/%d", t.Kind, len(t.Interfaces), t.VTableSize, len(t.Fields))
	for _, f := range t.Fields {
		fmt.Fprintf(&b, ",%s:%d", f.Name, f.Slot)
	}
	for _, m := range t.Methods {
		fmt.Fprintf(&b, ";%s:%d", m.Name, m.Slot)
	}
	return b.String()
}

// mapTypes decides, for each library type, which entry of the program it is:
// the stub of an exported class, an existing standard-library class or view
// of the same name and layout (an Error thrown by the library must be the
// Error a `catch` of the consumer names), or a new entry.
func (l *linker) mapTypes(lib *Library) error {
	exported := map[string]uint32{}
	for _, c := range lib.Classes {
		exported[c.Name] = c.Index
	}
	stubs := map[uint32]uint32{} // lib type -> stub type
	for j, t := range l.dst.Types {
		if j == 0 || t.Stub != l.id {
			continue
		}
		i, ok := exported[t.Name]
		if !ok {
			return &LinkError{Name: t.Name, Class: true, Msg: fmt.Sprintf("the library does not export the class %q", t.Name)}
		}
		stubs[i] = uint32(j)
	}
	have := map[string]uint32{}
	for j, t := range l.dst.Types {
		if j > 0 && t.Stub == "" && l.shared(l.dst, t) {
			have[l.fingerprint(l.dst, t)] = uint32(j)
		}
	}
	// The consumer compiles a generic class from the library's source, so
	// its instances exist twice (the library's own, and the consumer's); a
	// library instance is the consumer's when name and layout agree.
	generic := map[string]bool{}
	for _, g := range lib.Generics {
		generic[g] = true
	}
	inst := map[string]uint32{}
	for j, t := range l.dst.Types {
		if j > 0 && t.Stub == "" && t.Kind == TypeClass && isInstanceOf(t.Name, generic) && !l.shared(l.dst, t) {
			inst[l.fingerprint(l.dst, t)] = uint32(j)
		}
	}
	l.types = make([]uint32, len(l.lib.Types))
	l.fresh = make([]bool, len(l.lib.Types))
	l.stubbed = make([]bool, len(l.lib.Types))
	for i := 1; i < len(l.lib.Types); i++ {
		t := l.lib.Types[i]
		if j, ok := stubs[uint32(i)]; ok {
			st := l.dst.Types[j]
			if shape(st) != shape(t) {
				return &LinkError{Name: t.Name, Class: true, Msg: fmt.Sprintf("class %s: the declaration does not match the bytecode (declared %s, compiled %s)", t.Name, shape(st), shape(t))}
			}
			l.types[i], l.stubbed[i] = j, true
			continue
		}
		if t.Kind == TypeClass && isInstanceOf(t.Name, generic) && !l.shared(l.lib, t) {
			if j, ok := inst[l.fingerprint(l.lib, t)]; ok {
				l.types[i] = j
				continue
			}
		}
		key := ""
		if l.shared(l.lib, t) {
			key = l.fingerprint(l.lib, t)
			if j, ok := have[key]; ok {
				l.types[i] = j
				continue
			}
		}
		l.types[i] = uint32(len(l.dst.Types))
		l.fresh[i] = true
		l.dst.Types = append(l.dst.Types, t)
		if key != "" {
			have[key] = l.types[i]
		}
	}
	return nil
}

// isInstanceOf reports a type named like an instance of one of the generic
// classes: `Box<number>`.
func isInstanceOf(name string, generic map[string]bool) bool {
	i := strings.IndexByte(name, '<')
	return i > 0 && generic[name[:i]]
}

// shared reports whether t may be merged with an equal type of the other
// program: standard-library classes (an Error thrown by the library must be
// the Error a `catch` of the consumer names) and the structural views and
// shapes, which have no identity.
func (l *linker) shared(p *Program, t TypeInfo) bool {
	if t.Kind != TypeClass {
		return true
	}
	// A prelude class (Error...) has no file; a user class always has one.
	return t.File == 0 || (int(t.File) < len(p.Files) && stdFile(p.Files[t.File]))
}

// fingerprint is what two types must share to be one: kind, name, layout and
// the text of every member's type.
func (l *linker) fingerprint(p *Program, t TypeInfo) string {
	var b strings.Builder
	b.WriteString(shape(t))
	b.WriteString("|" + t.Name)
	for _, f := range t.Fields {
		b.WriteString("," + p.describe(f.VT, l.canon))
	}
	for _, m := range t.Methods {
		b.WriteString(";" + p.describe(m.Sig, l.canon))
	}
	if int(t.SuperIndex) < len(p.Types) && t.SuperIndex != 0 {
		b.WriteString("^" + p.Types[t.SuperIndex].Name)
	}
	return b.String()
}

// LayoutDigest is a short digest of the layout of a class: what a unit that
// refers to it checks at link time instead of carrying the layout.
func LayoutDigest(p *Program, t TypeInfo) string {
	l := &linker{canon: true}
	sum := sha256.Sum256([]byte(l.fingerprint(p, t)))
	return hex.EncodeToString(sum[:8])
}

// vtKey identifies a descriptor of the program's table.
func vtKey(n VTNode) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%d/%d/%d", n.Kind, n.Type, n.Elem)
	for _, c := range n.List {
		b.WriteByte(',')
		b.WriteString(strconv.Itoa(int(c)))
	}
	return b.String()
}

func (l *linker) mapVTypes() {
	if len(l.dst.VTypes) == 0 {
		l.dst.VTypes = []VTNode{{}}
	}
	if l.vtIdx == nil {
		l.vtIdx = map[string]uint32{}
		for i, n := range l.dst.VTypes {
			if i > 0 {
				if _, dup := l.vtIdx[vtKey(n)]; !dup {
					l.vtIdx[vtKey(n)] = uint32(i)
				}
			}
		}
	}
	l.vts = make([]uint32, len(l.lib.VTypes))
	for i, n := range l.lib.VTypes {
		if i == 0 {
			continue
		}
		m := VTNode{Kind: n.Kind, Elem: l.vts[n.Elem]}
		if n.Kind == VTObject && n.Type != 0 {
			m.Type = l.types[n.Type]
		}
		for _, c := range n.List {
			m.List = append(m.List, l.vts[c])
		}
		if n.Kind == VTUnion { // the compiler lists a union's members by index
			sort.Slice(m.List, func(a, b int) bool { return m.List[a] < m.List[b] })
		}
		k := vtKey(m)
		j, ok := l.vtIdx[k]
		if !ok {
			j = uint32(len(l.dst.VTypes))
			l.dst.VTypes = append(l.dst.VTypes, m)
			l.vtIdx[k] = j
		}
		l.vts[i] = j
	}
}

func (l *linker) vt(i uint32) uint32 {
	if int(i) >= len(l.vts) {
		return i
	}
	return l.vts[i]
}

// fixTypes rewrites the indices inside the appended types and compares the
// fields of every matched class with its declaration.
func (l *linker) fixTypes() error {
	for i := 1; i < len(l.lib.Types); i++ {
		t := l.lib.Types[i]
		j := l.types[i]
		if !l.fresh[i] {
			if l.stubbed[i] && l.units {
				if want := l.checks[i]; want != "" && want != LayoutDigest(l.dst, l.dst.Types[j]) {
					return fmt.Errorf("class %s has another layout than the one the unit was compiled against", t.Name)
				}
			} else if l.stubbed[i] {
				if err := l.sameLayout(l.dst.Types[j], t); err != nil {
					return err
				}
			}
			continue
		}
		out := &l.dst.Types[j]
		out.SuperIndex = l.types[t.SuperIndex]
		out.Interfaces = make([]uint32, len(t.Interfaces))
		for k, x := range t.Interfaces {
			out.Interfaces[k] = l.types[x]
		}
		out.Fields = append([]Field(nil), t.Fields...)
		for k := range out.Fields {
			out.Fields[k].VT = l.vt(out.Fields[k].VT)
		}
		out.Methods = append([]Method(nil), t.Methods...)
		out.File = l.files[t.File]
		// FuncIndex and Sig follow once the function map exists.
	}
	return nil
}

// sameLayout checks the declared class against the compiled one: the same
// base, interfaces and field types.
func (l *linker) sameLayout(have, lib TypeInfo) error {
	if have.SuperIndex != l.types[lib.SuperIndex] {
		return &LinkError{Name: lib.Name, Class: true, Msg: fmt.Sprintf("class %s: the declaration extends a different class than the bytecode", lib.Name)}
	}
	if len(lib.Fields) != len(have.Fields) || len(lib.Methods) != len(have.Methods) {
		return &LinkError{Name: lib.Name, Class: true, Msg: fmt.Sprintf("class %s: the declaration has %d field(s) and %d method(s), the bytecode %d and %d", lib.Name,
			len(have.Fields), len(have.Methods), len(lib.Fields), len(lib.Methods))}
	}
	for k, f := range lib.Fields {
		if f.Repr != have.Fields[k].Repr {
			return &LinkError{Name: lib.Name, Class: true, Msg: fmt.Sprintf("class %s: field %q is declared with a different kind of type than the bytecode's", lib.Name, f.Name)}
		}
		if got := l.vt(f.VT); got != have.Fields[k].VT {
			return &LinkError{Name: lib.Name, Class: true, Msg: fmt.Sprintf("class %s: field %q is declared as %s but compiled as %s", lib.Name, f.Name,
				l.dst.describeVT(have.Fields[k].VT), l.dst.describeVT(got))}
		}
	}
	for k, m := range lib.Methods {
		if got := l.vt(m.Sig); got != have.Methods[k].Sig {
			return &LinkError{Name: lib.Name, Class: true, Msg: fmt.Sprintf("class %s: method %q is declared as %s but compiled as %s", lib.Name, m.Name,
				l.dst.describeVT(have.Methods[k].Sig), l.dst.describeVT(got))}
		}
	}
	return nil
}

// describeVT renders a descriptor for a diagnostic.
func (p *Program) describeVT(i uint32) string { return p.describe(i, false) }

// describe is describeVT; with canon the members of a union are listed in
// text order, so two programs that number the members differently agree.
func (p *Program) describe(i uint32, canon bool) string {
	if i == 0 {
		return "void"
	}
	// A node budget: a closure of 255 parameters, each one a closure of 255
	// parameters, six deep, would be 255^6 nodes (gigabytes of text).
	budget := 2000
	var walk func(i uint32, depth int) string
	walk = func(i uint32, depth int) string {
		if i == 0 {
			return "void"
		}
		if budget--; budget < 0 || int(i) >= len(p.VTypes) || depth > 6 {
			return "?"
		}
		n := p.VTypes[i]
		switch n.Kind {
		case VTObject:
			if n.Type != 0 && int(n.Type) < len(p.Types) {
				return p.Types[n.Type].Name
			}
		case VTArray:
			return walk(n.Elem, depth+1) + "[]"
		case VTPromise:
			return "Promise<" + walk(n.Elem, depth+1) + ">"
		case VTClosure:
			ps := make([]string, len(n.List))
			for k, c := range n.List {
				ps[k] = walk(c, depth+1)
			}
			return "(" + strings.Join(ps, ", ") + ") => " + walk(n.Elem, depth+1)
		case VTUnion:
			ms := make([]string, len(n.List))
			for k, c := range n.List {
				ms[k] = walk(c, depth+1)
			}
			if canon {
				sort.Strings(ms)
			}
			return strings.Join(ms, " | ")
		}
		return vtKindNames[n.Kind]
	}
	return walk(i, 0)
}

// mapFuncs decides each library function's slot: the stub it implements, or
// a new one.
func (l *linker) mapFuncs(lib *Library) error {
	exported := map[string]uint32{}
	for _, f := range lib.Funcs {
		exported[f.Name] = f.Index
	}
	exported[InitStub] = uint32(l.lib.Entry)
	l.funcs = make([]uint32, len(l.lib.Functions))
	taken := map[uint32]bool{}
	for k, f := range l.dst.Functions {
		if f.Stub != l.id {
			continue
		}
		i, ok := exported[f.Name]
		if !ok {
			return &LinkError{Name: f.Name, Msg: fmt.Sprintf("the library does not export %q", f.Name)}
		}
		if taken[i] {
			return &LinkError{Name: f.Name, Msg: fmt.Sprintf("%q is declared twice", f.Name)}
		}
		taken[i] = true
		l.funcs[i] = uint32(k)
	}
	next := uint32(len(l.dst.Functions))
	for i := range l.lib.Functions {
		if !taken[uint32(i)] {
			l.funcs[i] = next
			next++
		}
	}
	l.finishMethods()
	return nil
}

// finishMethods rewrites the function and signature of every method of the
// appended types, once the function map exists.
func (l *linker) finishMethods() {
	for i := 1; i < len(l.lib.Types); i++ {
		if !l.fresh[i] {
			continue
		}
		out := &l.dst.Types[l.types[i]]
		for k := range out.Methods {
			if out.Methods[k].FuncIndex != 0 {
				out.Methods[k].FuncIndex = l.funcs[out.Methods[k].FuncIndex]
			}
			out.Methods[k].Sig = l.vt(out.Methods[k].Sig)
		}
	}
}

func (l *linker) mapGlobals(lib *Library) error {
	at := map[string]uint32{}
	for i, g := range l.dst.Globals {
		at[g] = uint32(i)
	}
	vars := map[string]uint32{}
	for _, v := range lib.Vars {
		vars[v.Name] = v.Index
	}
	l.globals = make([]uint32, len(l.lib.Globals))
	taken := make([]bool, len(l.lib.Globals))
	for k, st := range l.dst.GlobalStubs {
		if st.Lib != l.id {
			continue
		}
		i, ok := vars[st.Name]
		if !ok {
			return &LinkError{Name: st.Name, Var: true, Msg: fmt.Sprintf("the library does not export the variable %q", st.Name)}
		}
		if taken[i] {
			return &LinkError{Name: st.Name, Var: true, Msg: fmt.Sprintf("%q is declared twice", st.Name)}
		}
		if got, have := l.vt(l.lib.GlobalTypes[i]), l.dst.GlobalTypes[st.Index]; got != have {
			return &LinkError{Name: st.Name, Var: true, Msg: fmt.Sprintf("variable %q is declared as %s but compiled as %s", st.Name,
				l.dst.describeVT(have), l.dst.describeVT(got))}
		}
		taken[i] = true
		l.globals[i] = st.Index
		l.dst.GlobalStubs[k].Lib = ""
	}
	for i, g := range l.lib.Globals {
		if taken[i] {
			continue
		}
		if j, ok := at[g]; ok && stdFile(g) {
			l.globals[i] = j
			continue
		}
		l.globals[i] = uint32(len(l.dst.Globals))
		l.dst.Globals = append(l.dst.Globals, g)
		l.dst.GlobalTypes = append(l.dst.GlobalTypes, l.vt(l.lib.GlobalTypes[i]))
	}
	return nil
}

func (l *linker) mapNatives() error {
	at := l.nativeAt
	key := func(n NativeRef) string {
		return fmt.Sprintf("%s/%d/%t/%v/%d", n.Name, n.ArgCount, n.IsAsync, n.Params, n.Result)
	}
	if at == nil {
		at = map[string]uint32{}
		for i, n := range l.dst.Natives {
			at[key(n)] = uint32(i)
		}
	}
	l.natives = make([]uint32, len(l.lib.Natives))
	for i, n := range l.lib.Natives {
		if _, ok := builtinNatives[n.Name]; !ok {
			return fmt.Errorf("the library calls the native %q, which this VM does not provide", n.Name)
		}
		m := n
		m.Params = make([]uint32, len(n.Params))
		for k, x := range n.Params {
			m.Params[k] = l.vt(x)
		}
		m.Result = l.vt(n.Result)
		if err := l.dst.checkNativeRef(m); err != nil {
			return fmt.Errorf("the library's native call: %w", err)
		}
		j, ok := at[key(m)]
		if !ok {
			j = uint32(len(l.dst.Natives))
			l.dst.Natives = append(l.dst.Natives, m)
			at[key(m)] = j
		}
		l.natives[i] = j
	}
	return nil
}

// copyFuncs places every library function: in its stub's slot, or appended.
func (l *linker) copyFuncs() error {
	nfuncs := len(l.dst.Functions)
	for _, j := range l.funcs {
		if int(j)+1 > nfuncs {
			nfuncs = int(j) + 1
		}
	}
	out := make([]*Function, nfuncs)
	copy(out, l.dst.Functions)
	for i, f := range l.lib.Functions {
		j := l.funcs[i]
		g, err := l.function(f)
		if err != nil {
			return fmt.Errorf("function %q: %w", f.Name, err)
		}
		if stub := out[j]; stub != nil && stub.Stub == l.id {
			if err := l.sameSignature(stub, g); err != nil {
				return err
			}
		}
		out[j] = g
	}
	l.dst.Functions = out
	return nil
}

// sameSignature compares a stub (its declaration) with the compiled function
// that replaces it.
func (l *linker) sameSignature(stub, g *Function) error {
	same := stub.ParamCount == g.ParamCount && stub.Async == g.Async && stub.Gen == g.Gen && stub.Result == g.Result
	for i := 0; same && i < int(stub.ParamCount); i++ {
		same = i < len(stub.LocalTypes) && i < len(g.LocalTypes) && stub.LocalTypes[i] == g.LocalTypes[i]
	}
	if same {
		return nil
	}
	return &LinkError{Name: stub.Name, Msg: fmt.Sprintf("%q is declared %s but the bytecode is %s", stub.Name,
		l.dst.signatureText(stub), l.dst.signatureText(g))}
}

func (p *Program) signatureText(f *Function) string {
	ps := make([]string, f.ParamCount)
	for i := range ps {
		ps[i] = "?"
		if i < len(f.LocalTypes) {
			ps[i] = p.describeVT(f.LocalTypes[i])
		}
	}
	r := p.describeVT(f.Result)
	if f.Async {
		r = "Promise<" + r + ">"
	}
	return "(" + strings.Join(ps, ", ") + ") => " + r
}

// index adapts a lookup table to idxMap's form; an entry noIdx is a hole.
func table(t []uint32) func(uint32) (uint32, bool) {
	return func(i uint32) (uint32, bool) {
		if int(i) >= len(t) || t[i] == noIdx {
			return 0, false
		}
		return t[i], true
	}
}

// idx is the linker's tables as an idxMap.
func (l *linker) idx() *idxMap {
	return &idxMap{
		Const: table(l.consts), Global: table(l.globals), Func: table(l.funcs), Native: table(l.natives), Type: table(l.types),
		File: func(i uint32) uint32 { return l.files[i] }, VT: l.vt,
	}
}

// function copies f with every index rewritten.
func (l *linker) function(f *Function) (*Function, error) { return l.idx().function(f) }

// copyMeta carries the class metadata (constructor parameters, decorator
// sites, providers) of the classes the library adds.
func (l *linker) copyMeta() {
	ref := func(t TypeRefInfo) TypeRefInfo {
		var walk func(t TypeRefInfo) TypeRefInfo
		walk = func(t TypeRefInfo) TypeRefInfo {
			if t.Class != 0 && int(t.Class) < len(l.types) {
				t.Class = l.types[t.Class]
			}
			args := make([]TypeRefInfo, len(t.Args))
			for i, a := range t.Args {
				args[i] = walk(a)
			}
			t.Args = args
			return t
		}
		return walk(t)
	}
	for _, m := range l.lib.Classes {
		if int(m.Type) >= len(l.fresh) || !l.fresh[m.Type] {
			continue
		}
		n := ClassMeta{Type: l.types[m.Type]}
		for _, c := range m.Ctor {
			n.Ctor = append(n.Ctor, CtorParam{Name: c.Name, Type: ref(c.Type)})
		}
		for _, f := range m.Fields {
			n.Fields = append(n.Fields, FieldMeta{Name: f.Name, Readonly: f.Readonly, Type: ref(f.Type)})
		}
		for _, s := range m.Sites {
			s.File = l.files[s.File]
			n.Sites = append(n.Sites, s)
		}
		if pi := m.Provider; pi != nil {
			q := *pi
			q.Provides = nil
			for _, x := range pi.Provides {
				q.Provides = append(q.Provides, l.types[x])
			}
			q.Deps = nil
			for _, d := range pi.Deps {
				if d.Type != 0 {
					d.Type = l.types[d.Type]
				}
				q.Deps = append(q.Deps, d)
			}
			n.Provider = &q
		}
		l.dst.Classes = append(l.dst.Classes, n)
	}
	l.dst.metaIdx = nil
}

// validateLinkable checks a relation between a library's tables that Link
// indexes without a check: every global has a declared type.
func validateLinkable(p *Program) error {
	if len(p.Globals) != len(p.GlobalTypes) {
		return fmt.Errorf("the library declares %d globals but %d global types", len(p.Globals), len(p.GlobalTypes))
	}
	return nil
}
