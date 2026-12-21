package vm

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"math/big"
	"strings"
)

// Constant is one constant pool entry. Only the field matching Kind is valid.
type Constant struct {
	Kind ConstKind
	Num  float64
	I32  int32
	I64  int64
	Str  string
}

// Line maps a code offset to a source position: the line and the file, an
// index into Program.Files (0 is "no file").
type Line struct {
	Offset uint32
	Line   uint32
	File   uint32
	// Col is the 1-based column of the statement or expression the entry
	// starts, 0 when unknown. It exists only in an image built with debug
	// info (version 9).
	Col uint32
}

// LocalVar is one row of a function's locals table (debug info, version 9): a
// source variable, its static type as written in the language, the frame slot
// that holds it and the half-open range of code offsets where it is live.
type LocalVar struct {
	Name  string
	Type  string
	Slot  uint16
	Start uint32
	End   uint32
}

// Upvalue describes how a closure captures one variable.
type Upvalue struct {
	// FromLocal selects the enclosing frame's local slot; otherwise the
	// enclosing function's upvalue at Index.
	FromLocal bool
	Index     uint16
	// Cell records that the captured slot holds a cell (shared, mutable)
	// rather than a value copied into the closure. The interpreter does not
	// need it; the disassembler and the stage-11 collector do.
	Cell bool
	// Name and Type say which variable of the enclosing function the
	// upvalue is and its static type. Debug info (version 9): empty in a
	// release image.
	Name, Type string
	// VT is the declared type of the captured variable (version 11), the
	// value a cell holds when Cell is set.
	VT uint32
}

// Handler is one exception handler: the protected range, where to resume, and
// which type it catches. TypeIndex 0 catches everything, which is how a
// `finally` block is represented.
type Handler struct {
	StartPC   uint32
	EndPC     uint32
	HandlerPC uint32
	TypeIndex uint32
	// Finally marks the handler of a `finally` block (or a `defer`): the one
	// kind of handler that also runs when a generator is closed with return().
	Finally bool
}

// Field is one object field. Repr tells the garbage collector whether the slot
// holds a pointer, without consulting any type information at runtime.
type Field struct {
	Name string
	Slot uint16
	Repr Repr
	// VT is the declared type of the field, an index into Program.VTypes
	// (version 11); 0 in a program without declarations.
	VT uint32
}

// Method is one vtable slot. FuncIndex 0 means abstract.
type Method struct {
	Name      string
	Slot      uint16
	FuncIndex uint32
	// Sig is the method's type without its receiver, a closure descriptor
	// of Program.VTypes (version 11).
	Sig uint32
}

// TypeKind distinguishes a class, an interface and an object shape.
type TypeKind byte

// Type table kinds. A class is nominal, with a vtable. An interface is a
// structural view: its fields and methods are the members GET_PROP,
// SET_PROP and INVOKE_INTERFACE address. An object is the shape of an
// object literal; it can be created with NEW and also serves as a view.
const (
	TypeClass     TypeKind = 0
	TypeInterface TypeKind = 1
	TypeObject    TypeKind = 2
)

// TypeInfo is one entry of the type table. Index 0 of the table is reserved
// for "no type", so a zero TypeIndex can mean absent.
type TypeInfo struct {
	Kind       TypeKind
	Name       string
	SuperIndex uint32
	Interfaces []uint32
	Fields     []Field
	Methods    []Method
	VTableSize uint16
	// File and Line say where a class is declared (debug info, version 9):
	// two classes of one name in different files differ in nothing else the
	// bytecode records, and the debugger's evaluation must tell them apart.
	File, Line uint32
	// Stub names the compiled library that implements a class the compiler
	// declared from a .d.tsv (stage 39b). Never serialized: Program.Link
	// replaces the declaration with the library's class.
	Stub string
}

// Function is one entry of the function table.
type Function struct {
	Name       string
	ParamCount uint16
	LocalCount uint16
	MaxStack   uint16
	// Async marks an async function: calling it creates the Promise its
	// frame settles (spec/concurrency.md).
	Async bool
	// Gen marks the body of a generator: GEN_NEW makes a generator of its
	// closure and GEN_YIELD suspends it (spec/bytecode.md, stage 21).
	Gen      bool
	Upvalues []Upvalue
	Code     []byte
	Handlers []Handler
	Lines    []Line
	// LocalNames names each local slot in slot order, parameters first. It is
	// debug info: it may be empty, or shorter than LocalCount.
	LocalNames []string
	// Locals is the debug locals table: empty in a release image.
	Locals []LocalVar
	// LocalTypes declares the type of each local slot, parameters first
	// (version 11): for a slot that a cell replaces, the type of the
	// variable it holds. Result is what RET_VAL returns (0 for a function
	// that returns nothing); an async function's caller gets a Promise of it.
	LocalTypes []uint32
	Result     uint32
	// Hints types the instructions whose result the opcode alone does not
	// give: NEW_ARRAY, ARRAY_LIT and PROMISE_NEW (version 11). Sorted by PC.
	Hints []Hint
	// Stub names the compiled library whose code replaces this body-less
	// declaration (stage 39b). Never serialized; see Program.Link.
	Stub string

	// expect is filled by Verify, never serialized: per instruction offset,
	// what the call site of a CALL_CLOSURE, INVOKE_VIRTUAL or
	// INVOKE_INTERFACE leaves on the stack (expectNone, expectValue; 0 for
	// every other offset). Nil in a function that has no such call or was
	// never verified. See Machine.expectResult.
	expect []uint8
}

const (
	expectNone  = 1
	expectValue = 2
)

// leavesValue reports whether calling f leaves a value for its caller: its
// result, or the Promise an async function's frame settles.
func (f *Function) leavesValue() bool { return f.Async || f.Result != 0 }

// methodName names the method at a vtable slot of t for a diagnostic. A slot
// is not an index into Methods (an inherited or abstract slot has gaps).
func (t *TypeInfo) methodName(slot uint16) string {
	for _, m := range t.Methods {
		if m.Slot == slot {
			return m.Name
		}
	}
	return "?"
}

// Hint says what type the instruction at PC produces, an index into
// Program.VTypes.
type Hint struct {
	PC uint32
	VT uint32
}

// LineAt returns the source line for a program counter, using the last entry
// whose offset is at or before pc.
func (f *Function) LineAt(pc int) int {
	_, line := f.PosAt(pc)
	return line
}

// PosAt is LineAt with the file index of the same line entry.
func (f *Function) PosAt(pc int) (file uint32, line int) {
	file, line, _ = f.PosColAt(pc)
	return file, line
}

// PosColAt is PosAt with the column of the same entry (0 without debug info).
func (f *Function) PosColAt(pc int) (file uint32, line, col int) {
	for _, e := range f.Lines {
		if int(e.Offset) > pc {
			break
		}
		file, line, col = e.File, int(e.Line), int(e.Col)
	}
	return file, line, col
}

// NativeRef is a native function this module calls. The VM resolves Name to a
// host function at load time, so bytecode stays valid as the host registry
// grows and an unknown native fails loudly instead of mid-execution.
type NativeRef struct {
	Name     string
	ArgCount uint8
	IsAsync  bool
	// Params and Result are the signature this call site relies on (version
	// 11); Result 0 means the native pushes nothing.
	Params []uint32
	Result uint32
}

// Program is a loaded bytecode module.
type Program struct {
	Entry int
	// Globals names the module-level variables, addressed by index through
	// LOAD_GLOBAL and STORE_GLOBAL. The names are for diagnostics only.
	Globals []string
	// Files names the source files the line tables refer to; index 0 is the
	// reserved "no file".
	Files []string
	Flags uint16
	// Checksum is the hex SHA-256 trailer of the image this program was
	// loaded from; empty for a program built in memory.
	Checksum  string
	Constants []Constant
	Types     []TypeInfo
	Functions []*Function
	Natives   []NativeRef
	// VTypes is the type descriptor table (version 11) that every other
	// declaration indexes; entry 0 is "no value". GlobalTypes declares each
	// global.
	VTypes      []VTNode
	GlobalTypes []uint32
	// GlobalStubs marks the globals the compiler declared from a .d.tsv
	// (`declare const x: T;`, stage 55a); never serialized. Program.Link
	// points each at the library's global.
	GlobalStubs []GlobalStub
	// Classes is the metadata table (version 6, extended in 7): one entry per class with its
	// constructor parameter types and decorator sites.
	Classes []ClassMeta
	// metaIdx finds a ClassMeta by type index; built on first use.
	metaIdx map[uint32]*ClassMeta
}

// TypeRefKind is the kind of a TypeRefInfo.
type TypeRefKind byte

// Kinds of a type descriptor, in the order of the language's TypeRef.kind.
const (
	RefClass TypeRefKind = iota
	RefInterface
	RefPrimitive
	RefArray
	RefFunction
	RefUnion
	RefNull
	refKinds
)

// MaxTypeRefDepth bounds the nesting of a type descriptor, so a hostile image
// cannot make the loader or the flattening native recurse without limit.
const MaxTypeRefDepth = 32

// TypeRefInfo describes a static type for the runtime: its name, kind,
// nullability, generic arguments and, for a class, its type table entry.
type TypeRefInfo struct {
	Name     string
	Kind     TypeRefKind
	Nullable bool
	Args     []TypeRefInfo
	// Class is the type table index of the class or of the named interface
	// the descriptor stands for (version 7), or 0 (a primitive, `Promise`,
	// an anonymous object type...).
	Class uint32
}

// CtorParam is one constructor parameter: its name and static type.
type CtorParam struct {
	Name string
	Type TypeRefInfo
}

// FieldMeta is one public instance field a class declares itself (version 13):
// its name, whether it is readonly and its static type.
type FieldMeta struct {
	Name     string
	Readonly bool
	Type     TypeRefInfo
}

// SiteTarget is what a decorator is placed on.
type SiteTarget byte

// Decorator targets.
const (
	SiteClass SiteTarget = iota
	SiteMethod
	SiteField
	SiteParam
	siteTargets
)

// DecoratorSite is one decorator written in the source: where it stands and
// what it decorates. Member is empty for a class; for a parameter it is the
// method's name ("constructor" for the constructor) and Param the index.
type DecoratorSite struct {
	Target SiteTarget
	Member string
	Static bool
	Param  uint16
	Name   string
	File   uint32
	Line   uint32
	Col    uint32
}

// Lifecycles of a provider, in the order of the language's Lifecycle type.
const (
	LifeTransient byte = iota
	LifeSingleton
	LifeScoped
	lifecycles
)

// DepKind says how a constructor parameter of a provider is resolved.
type DepKind byte

// Kinds of dependency (version 7): by class, by interface, by name (a string
// token) or every implementation of an interface.
const (
	DepClass DepKind = iota
	DepInterface
	DepName
	DepAll
	depKinds
)

// Dep is one constructor parameter of a provider as the compiler validated
// it: Type is the type table index of the class or interface it asks for (0
// for a name) and Name the token name of a string token. Optional marks a
// parameter typed `T | null`, which is null when nothing provides it.
type Dep struct {
	Kind     DepKind
	Type     uint32
	Name     string
	Optional bool
}

// ProviderInfo is the dependency-injection entry of an injectable class
// (version 7): its lifecycle, options as written, the interfaces it provides
// and the dependencies of its constructor, one per parameter.
type ProviderInfo struct {
	Lifecycle byte
	Scope     string
	Name      string
	Tags      []string
	Eager     bool
	Provides  []uint32
	Deps      []Dep
}

// ClassMeta is the static metadata of one class. Provider is set only for a
// class marked @injectable, @singleton or @scoped.
type ClassMeta struct {
	Type     uint32
	Ctor     []CtorParam
	Fields   []FieldMeta
	Sites    []DecoratorSite
	Provider *ProviderInfo
}

// classMeta finds the metadata of the class at type index t.
func (p *Program) classMeta(t uint32) *ClassMeta {
	if p.metaIdx == nil {
		p.metaIdx = make(map[uint32]*ClassMeta, len(p.Classes))
		for i := range p.Classes {
			p.metaIdx[p.Classes[i].Type] = &p.Classes[i]
		}
	}
	return p.metaIdx[t]
}

// writer appends fields in the .tsvc encoding.
type writer struct{ b []byte }

func (w *writer) u8(v byte)      { w.b = append(w.b, v) }
func (w *writer) u16(v uint16)   { w.b = binary.LittleEndian.AppendUint16(w.b, v) }
func (w *writer) u32(v uint32)   { w.b = binary.LittleEndian.AppendUint32(w.b, v) }
func (w *writer) i32(v int32)    { w.u32(uint32(v)) }
func (w *writer) i64(v int64)    { w.b = binary.LittleEndian.AppendUint64(w.b, uint64(v)) }
func (w *writer) f64(v float64)  { w.b = binary.LittleEndian.AppendUint64(w.b, math.Float64bits(v)) }
func (w *writer) str(v string)   { w.u32(uint32(len(v))); w.b = append(w.b, v...) }
func (w *writer) bool(v bool)    { w.u8(boolByte(v)) }
func (w *writer) bytes(v []byte) { w.u32(uint32(len(v))); w.b = append(w.b, v...) }

func boolByte(v bool) byte {
	if v {
		return 1
	}
	return 0
}

// Marshal serializes the program in the .tsvc format described by
// spec/bytecode.md.
func (p *Program) Marshal() ([]byte, error) {
	if p.Entry < 0 || p.Entry >= len(p.Functions) {
		return nil, fmt.Errorf("entry index %d is out of range for %d functions",
			p.Entry, len(p.Functions))
	}
	if len(p.Constants) > math.MaxUint32 || len(p.Functions) > math.MaxUint32 {
		return nil, fmt.Errorf("program is too large to serialize")
	}

	debug := p.Flags&FlagDebugInfo != 0
	w := &writer{}
	w.u32(Magic)
	w.u16(Version)
	w.u16(p.Flags)
	w.u32(uint32(p.Entry))
	w.u32(uint32(len(p.Globals)))
	for _, name := range p.Globals {
		w.str(name)
	}

	w.u32(uint32(len(p.Files)))
	for _, name := range p.Files {
		w.str(name)
	}

	w.u32(uint32(len(p.Constants)))
	for i, c := range p.Constants {
		w.u8(byte(c.Kind))
		switch c.Kind {
		case ConstNumber:
			w.f64(c.Num)
		case ConstI32:
			w.i32(c.I32)
		case ConstI64:
			w.i64(c.I64)
		case ConstString, ConstBigint:
			w.str(c.Str)
		default:
			return nil, fmt.Errorf("constant %d has unknown tag %d", i, c.Kind)
		}
	}

	w.u32(uint32(len(p.Types)))
	for _, t := range p.Types {
		w.u8(byte(t.Kind))
		w.str(t.Name)
		w.u32(t.SuperIndex)
		w.u32(uint32(len(t.Interfaces)))
		for _, idx := range t.Interfaces {
			w.u32(idx)
		}
		w.u32(uint32(len(t.Fields)))
		for _, f := range t.Fields {
			w.str(f.Name)
			w.u16(f.Slot)
			w.u8(byte(f.Repr))
		}
		w.u32(uint32(len(t.Methods)))
		for _, m := range t.Methods {
			w.str(m.Name)
			w.u16(m.Slot)
			w.u32(m.FuncIndex)
		}
		w.u16(t.VTableSize)
		if debug {
			w.u32(t.File)
			w.u32(t.Line)
		}
	}

	w.u32(uint32(len(p.Functions)))
	for _, f := range p.Functions {
		w.str(f.Name)
		w.u8(boolByte(f.Async) | boolByte(f.Gen)<<1)
		w.u16(f.ParamCount)
		w.u16(f.LocalCount)
		w.u16(f.MaxStack)
		w.u32(uint32(len(f.Upvalues)))
		for _, u := range f.Upvalues {
			w.bool(u.FromLocal)
			w.u16(u.Index)
			w.bool(u.Cell)
			if debug {
				w.str(u.Name)
				w.str(u.Type)
			}
		}
		w.bytes(f.Code)
		w.u32(uint32(len(f.Handlers)))
		for _, h := range f.Handlers {
			w.u32(h.StartPC)
			w.u32(h.EndPC)
			w.u32(h.HandlerPC)
			w.u32(h.TypeIndex)
			w.bool(h.Finally)
		}
		w.u32(uint32(len(f.Lines)))
		for _, l := range f.Lines {
			w.u32(l.Offset)
			w.u32(l.Line)
			w.u32(l.File)
			if debug {
				w.u32(l.Col)
			}
		}
		w.u32(uint32(len(f.LocalNames)))
		for _, name := range f.LocalNames {
			w.str(name)
		}
		if debug {
			w.u32(uint32(len(f.Locals)))
			for _, lv := range f.Locals {
				w.str(lv.Name)
				w.str(lv.Type)
				w.u16(lv.Slot)
				w.u32(lv.Start)
				w.u32(lv.End)
			}
		}
	}

	w.u32(uint32(len(p.Natives)))
	for _, n := range p.Natives {
		w.str(n.Name)
		w.u8(n.ArgCount)
		w.bool(n.IsAsync)
	}

	w.u32(uint32(len(p.Classes)))
	for _, c := range p.Classes {
		w.u32(c.Type)
		w.u32(uint32(len(c.Ctor)))
		for _, prm := range c.Ctor {
			w.str(prm.Name)
			w.typeRef(prm.Type)
		}
		w.u32(uint32(len(c.Fields)))
		for _, f := range c.Fields {
			w.str(f.Name)
			w.bool(f.Readonly)
			w.typeRef(f.Type)
		}
		w.u32(uint32(len(c.Sites)))
		for _, s := range c.Sites {
			w.u8(byte(s.Target))
			w.str(s.Member)
			w.bool(s.Static)
			w.u16(s.Param)
			w.str(s.Name)
			w.u32(s.File)
			w.u32(s.Line)
			w.u32(s.Col)
		}
		w.bool(c.Provider != nil)
		if c.Provider != nil {
			w.provider(c.Provider)
		}
	}

	p.writeTypeInfo(w)

	sum := sha256.Sum256(w.b)
	return append(w.b, sum[:]...), nil
}

// ChecksumSize is the length of the SHA-256 trailer of a .tsvc.
const ChecksumSize = sha256.Size

// Checksum returns the SHA-256 stored in the trailer of a .tsvc image (not
// verified; Unmarshal does that).
func Checksum(data []byte) (string, error) {
	if len(data) < ChecksumSize {
		return "", fmt.Errorf("file too short for a checksum")
	}
	return hex.EncodeToString(data[len(data)-ChecksumSize:]), nil
}

func (w *writer) provider(p *ProviderInfo) {
	w.u8(p.Lifecycle)
	w.str(p.Scope)
	w.str(p.Name)
	w.u32(uint32(len(p.Tags)))
	for _, t := range p.Tags {
		w.str(t)
	}
	w.bool(p.Eager)
	w.u32(uint32(len(p.Provides)))
	for _, t := range p.Provides {
		w.u32(t)
	}
	w.u32(uint32(len(p.Deps)))
	for _, d := range p.Deps {
		w.u8(byte(d.Kind))
		w.u32(d.Type)
		w.str(d.Name)
		w.bool(d.Optional)
	}
}

func (w *writer) typeRef(t TypeRefInfo) {
	w.str(t.Name)
	w.u8(byte(t.Kind))
	w.bool(t.Nullable)
	w.u32(t.Class)
	w.u32(uint32(len(t.Args)))
	for _, a := range t.Args {
		w.typeRef(a)
	}
}

// reader reads the bytecode format, refusing to run past the end of input.
type reader struct {
	b []byte
	i int
}

func (r *reader) need(n int) error {
	if n < 0 || r.i+n > len(r.b) {
		return fmt.Errorf("truncated bytecode: want %d more byte(s) at offset %d, have %d",
			n, r.i, len(r.b)-r.i)
	}
	return nil
}

func (r *reader) u8() (byte, error) {
	if err := r.need(1); err != nil {
		return 0, err
	}
	v := r.b[r.i]
	r.i++
	return v, nil
}

func (r *reader) u16() (uint16, error) {
	if err := r.need(2); err != nil {
		return 0, err
	}
	v := binary.LittleEndian.Uint16(r.b[r.i:])
	r.i += 2
	return v, nil
}

func (r *reader) u32() (uint32, error) {
	if err := r.need(4); err != nil {
		return 0, err
	}
	v := binary.LittleEndian.Uint32(r.b[r.i:])
	r.i += 4
	return v, nil
}

func (r *reader) u64() (uint64, error) {
	if err := r.need(8); err != nil {
		return 0, err
	}
	v := binary.LittleEndian.Uint64(r.b[r.i:])
	r.i += 8
	return v, nil
}

func (r *reader) bool() (bool, error) {
	v, err := r.u8()
	return v != 0, err
}

func (r *reader) bytes(n int) ([]byte, error) {
	if err := r.need(n); err != nil {
		return nil, err
	}
	v := r.b[r.i : r.i+n]
	r.i += n
	return v, nil
}

func (r *reader) str() (string, error) {
	n, err := r.u32()
	if err != nil {
		return "", err
	}
	raw, err := r.bytes(int(n))
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// count reads a vec length, bounded by the bytes actually remaining so a
// corrupt length cannot drive a huge allocation.
func (r *reader) count(elemSize int) (int, error) {
	n, err := r.u32()
	if err != nil {
		return 0, err
	}
	if elemSize > 0 && int(n) > (len(r.b)-r.i)/elemSize+1 {
		return 0, fmt.Errorf("implausible element count %d at offset %d", n, r.i)
	}
	return int(n), nil
}

// Unmarshal parses a .tsvc image. It validates the header, every opcode, every
// index and every jump target, so the interpreter can run without bounds
// checks on the code stream.
func Unmarshal(data []byte) (prog *Program, err error) { return unmarshal(data, false) }

// ErrLibraryImage is the refusal of an image that is the code of a package.
const errLibraryImage = "this is the code of a compiled package (library), not a program: import the package from a .tsv entry file"

func unmarshal(data []byte, inLibrary bool) (prog *Program, err error) {
	defer recoverLoad(&err, &prog)
	r := &reader{b: data}

	magic, err := r.u32()
	if err != nil {
		return nil, fmt.Errorf("reading magic: %w", err)
	}
	if magic == MagicLib {
		return nil, fmt.Errorf("this is a compiled package (library) file, not a program: import it from a .tsv entry file")
	}
	if magic != Magic {
		return nil, fmt.Errorf("not a .tsvc file: magic is %#08x, want %#08x", magic, Magic)
	}
	version, err := r.u16()
	if err != nil {
		return nil, fmt.Errorf("reading version: %w", err)
	}
	if version != Version {
		// v1 used int/float with different division semantics, and v2 has no
		// global count, so reinterpreting either would change results.
		return nil, fmt.Errorf("unsupported bytecode version %d, this VM supports %d: rebuild the program with this tsv (versions before 11 have no type declarations)", version, Version)
	}

	// The trailer is the SHA-256 of every byte before it. It is checked before
	// anything else is parsed, so a modified or truncated file never reaches
	// the structural validation. It detects corruption and casual edits; it
	// is not authentication (see spec/decisions.md).
	if len(data) < ChecksumSize {
		return nil, fmt.Errorf("checksum mismatch (the file was modified or is corrupt)")
	}
	body := data[:len(data)-ChecksumSize]
	if sum := sha256.Sum256(body); !bytes.Equal(sum[:], data[len(body):]) {
		return nil, fmt.Errorf("checksum mismatch (the file was modified or is corrupt)")
	}
	r.b = body

	p := &Program{Checksum: hex.EncodeToString(data[len(body):])}
	if p.Flags, err = r.u16(); err != nil {
		return nil, fmt.Errorf("reading flags: %w", err)
	}
	if p.Flags&FlagLibrary != 0 && !inLibrary {
		return nil, errors.New(errLibraryImage)
	}
	entry, err := r.u32()
	if err != nil {
		return nil, fmt.Errorf("reading entry index: %w", err)
	}
	nGlobals, err := r.count(4)
	if err != nil {
		return nil, fmt.Errorf("reading global count: %w", err)
	}
	for i := 0; i < nGlobals; i++ {
		name, err := r.str()
		if err != nil {
			return nil, fmt.Errorf("reading global %d: %w", i, err)
		}
		p.Globals = append(p.Globals, name)
	}

	nFiles, err := r.count(4)
	if err != nil {
		return nil, fmt.Errorf("reading file count: %w", err)
	}
	for i := 0; i < nFiles; i++ {
		name, err := r.str()
		if err != nil {
			return nil, fmt.Errorf("reading file %d: %w", i, err)
		}
		p.Files = append(p.Files, name)
	}

	if p.Constants, err = readConstants(r); err != nil {
		return nil, err
	}
	if p.Types, err = readTypes(r, p.Flags&FlagDebugInfo != 0); err != nil {
		return nil, err
	}
	if p.Functions, err = readFunctions(r, p.Flags&FlagDebugInfo != 0); err != nil {
		return nil, err
	}
	if p.Natives, err = readNatives(r); err != nil {
		return nil, err
	}
	if p.Classes, err = readClasses(r); err != nil {
		return nil, err
	}
	if err := p.readTypeInfo(r); err != nil {
		return nil, err
	}

	if int(entry) >= len(p.Functions) {
		return nil, fmt.Errorf("entry index %d is out of range for %d functions",
			entry, len(p.Functions))
	}
	p.Entry = int(entry)

	if err := p.validate(); err != nil {
		return nil, err
	}
	// The descriptors are shared by the verifier, the disassembler and the
	// diagnostics, so a malformed table (a descriptor that names itself or a
	// later one) never gets that far.
	if len(p.VTypes) > 0 {
		if err := p.validateVTypes(); err != nil {
			return nil, err
		}
	}
	return p, nil
}

func readConstants(r *reader) ([]Constant, error) {
	n, err := r.count(5) // a tag plus the smallest payload
	if err != nil {
		return nil, fmt.Errorf("reading constant count: %w", err)
	}
	out := make([]Constant, 0, n)
	for i := 0; i < n; i++ {
		tag, err := r.u8()
		if err != nil {
			return nil, fmt.Errorf("reading constant %d: %w", i, err)
		}
		switch ConstKind(tag) {
		case ConstNumber:
			v, err := r.u64()
			if err != nil {
				return nil, fmt.Errorf("reading number constant %d: %w", i, err)
			}
			out = append(out, Constant{Kind: ConstNumber, Num: math.Float64frombits(v)})
		case ConstI32:
			v, err := r.u32()
			if err != nil {
				return nil, fmt.Errorf("reading i32 constant %d: %w", i, err)
			}
			out = append(out, Constant{Kind: ConstI32, I32: int32(v)})
		case ConstI64:
			v, err := r.u64()
			if err != nil {
				return nil, fmt.Errorf("reading i64 constant %d: %w", i, err)
			}
			out = append(out, Constant{Kind: ConstI64, I64: int64(v)})
		case ConstString, ConstBigint:
			s, err := r.str()
			if err != nil {
				return nil, fmt.Errorf("reading string constant %d: %w", i, err)
			}
			if ConstKind(tag) == ConstBigint {
				if err := checkBigConst(s); err != nil {
					return nil, fmt.Errorf("constant %d: %w", i, err)
				}
			}
			out = append(out, Constant{Kind: ConstKind(tag), Str: s})
		default:
			return nil, fmt.Errorf("unknown constant tag %d in constant %d", tag, i)
		}
	}
	return out, nil
}

func readTypes(r *reader, debug bool) ([]TypeInfo, error) {
	n, err := r.count(12)
	if err != nil {
		return nil, fmt.Errorf("reading type count: %w", err)
	}
	out := make([]TypeInfo, 0, n)
	for i := 0; i < n; i++ {
		t, err := readType(r, debug)
		if err != nil {
			return nil, fmt.Errorf("reading type %d: %w", i, err)
		}
		out = append(out, t)
	}
	return out, nil
}

func readType(r *reader, debug bool) (TypeInfo, error) {
	var t TypeInfo
	kind, err := r.u8()
	if err != nil {
		return t, err
	}
	t.Kind = TypeKind(kind)
	if t.Name, err = r.str(); err != nil {
		return t, err
	}
	if t.SuperIndex, err = r.u32(); err != nil {
		return t, err
	}

	nIfaces, err := r.count(4)
	if err != nil {
		return t, err
	}
	for k := 0; k < nIfaces; k++ {
		idx, err := r.u32()
		if err != nil {
			return t, err
		}
		t.Interfaces = append(t.Interfaces, idx)
	}

	nFields, err := r.count(7)
	if err != nil {
		return t, err
	}
	for k := 0; k < nFields; k++ {
		var f Field
		if f.Name, err = r.str(); err != nil {
			return t, err
		}
		if f.Slot, err = r.u16(); err != nil {
			return t, err
		}
		repr, err := r.u8()
		if err != nil {
			return t, err
		}
		f.Repr = Repr(repr)
		t.Fields = append(t.Fields, f)
	}

	nMethods, err := r.count(10)
	if err != nil {
		return t, err
	}
	for k := 0; k < nMethods; k++ {
		var m Method
		if m.Name, err = r.str(); err != nil {
			return t, err
		}
		if m.Slot, err = r.u16(); err != nil {
			return t, err
		}
		if m.FuncIndex, err = r.u32(); err != nil {
			return t, err
		}
		t.Methods = append(t.Methods, m)
	}

	if t.VTableSize, err = r.u16(); err != nil || !debug {
		return t, err
	}
	if t.File, err = r.u32(); err != nil {
		return t, err
	}
	t.Line, err = r.u32()
	return t, err
}

func readFunctions(r *reader, debug bool) ([]*Function, error) {
	n, err := r.count(20)
	if err != nil {
		return nil, fmt.Errorf("reading function count: %w", err)
	}
	out := make([]*Function, 0, n)
	for i := 0; i < n; i++ {
		f, err := readFunction(r, debug)
		if err != nil {
			return nil, fmt.Errorf("reading function %d: %w", i, err)
		}
		out = append(out, f)
	}
	return out, nil
}

func readFunction(r *reader, debug bool) (*Function, error) {
	f := &Function{}
	var err error
	if f.Name, err = r.str(); err != nil {
		return nil, err
	}
	flags, err := r.u8()
	if err != nil {
		return nil, err
	}
	if flags > 3 {
		return nil, fmt.Errorf("function %q has unknown flags %#x", f.Name, flags)
	}
	f.Async, f.Gen = flags&1 != 0, flags&2 != 0
	if f.ParamCount, err = r.u16(); err != nil {
		return nil, err
	}
	if f.LocalCount, err = r.u16(); err != nil {
		return nil, err
	}
	if f.MaxStack, err = r.u16(); err != nil {
		return nil, err
	}

	nUp, err := r.count(4)
	if err != nil {
		return nil, err
	}
	for k := 0; k < nUp; k++ {
		var u Upvalue
		if u.FromLocal, err = r.bool(); err != nil {
			return nil, err
		}
		if u.Index, err = r.u16(); err != nil {
			return nil, err
		}
		if u.Cell, err = r.bool(); err != nil {
			return nil, err
		}
		if debug {
			if u.Name, err = r.str(); err != nil {
				return nil, err
			}
			if u.Type, err = r.str(); err != nil {
				return nil, err
			}
		}
		f.Upvalues = append(f.Upvalues, u)
	}

	codeLen, err := r.u32()
	if err != nil {
		return nil, err
	}
	if f.Code, err = r.bytes(int(codeLen)); err != nil {
		return nil, err
	}

	nHandlers, err := r.count(17)
	if err != nil {
		return nil, err
	}
	for k := 0; k < nHandlers; k++ {
		var h Handler
		if h.StartPC, err = r.u32(); err != nil {
			return nil, err
		}
		if h.EndPC, err = r.u32(); err != nil {
			return nil, err
		}
		if h.HandlerPC, err = r.u32(); err != nil {
			return nil, err
		}
		if h.TypeIndex, err = r.u32(); err != nil {
			return nil, err
		}
		if h.Finally, err = r.bool(); err != nil {
			return nil, err
		}
		f.Handlers = append(f.Handlers, h)
	}

	lineSize := 12
	if debug {
		lineSize = 16
	}
	nLines, err := r.count(lineSize)
	if err != nil {
		return nil, err
	}
	for k := 0; k < nLines; k++ {
		off, err := r.u32()
		if err != nil {
			return nil, err
		}
		line, err := r.u32()
		if err != nil {
			return nil, err
		}
		file, err := r.u32()
		if err != nil {
			return nil, err
		}
		l := Line{Offset: off, Line: line, File: file}
		if debug {
			if l.Col, err = r.u32(); err != nil {
				return nil, err
			}
		}
		f.Lines = append(f.Lines, l)
	}

	nNames, err := r.count(4)
	if err != nil {
		return nil, err
	}
	for k := 0; k < nNames; k++ {
		name, err := r.str()
		if err != nil {
			return nil, err
		}
		f.LocalNames = append(f.LocalNames, name)
	}
	if !debug {
		return f, nil
	}
	nLocals, err := r.count(18)
	if err != nil {
		return nil, err
	}
	for k := 0; k < nLocals; k++ {
		var lv LocalVar
		if lv.Name, err = r.str(); err != nil {
			return nil, err
		}
		if lv.Type, err = r.str(); err != nil {
			return nil, err
		}
		if lv.Slot, err = r.u16(); err != nil {
			return nil, err
		}
		if lv.Start, err = r.u32(); err != nil {
			return nil, err
		}
		if lv.End, err = r.u32(); err != nil {
			return nil, err
		}
		f.Locals = append(f.Locals, lv)
	}
	return f, nil
}

// parseBigConst parses a bigint constant: an optional '-' and decimal digits.
// It is stricter than big.Int.SetString, which also accepts '+' and, with
// base 0, prefixes and underscores the format does not allow.
func parseBigConst(s string) (*big.Int, error) {
	if err := checkBigConst(s); err != nil {
		return nil, err
	}
	b, _ := new(big.Int).SetString(s, 10)
	return b, nil
}

// checkBigConst is parseBigConst without the conversion, which is quadratic
// in the digits: the loader only checks the form and the size caps, and the
// machine converts once.
func checkBigConst(s string) error {
	digits := strings.TrimPrefix(s, "-")
	if !isDigits(digits, 10) {
		return fmt.Errorf("malformed bigint constant %.40q", s)
	}
	if err := bigDigitsErr(digits, 10); err != nil {
		return fmt.Errorf("bigint constant of %d digits: %w", len(digits), err)
	}
	return nil
}

func readNatives(r *reader) ([]NativeRef, error) {
	n, err := r.count(6)
	if err != nil {
		return nil, fmt.Errorf("reading native count: %w", err)
	}
	out := make([]NativeRef, 0, n)
	for i := 0; i < n; i++ {
		var ref NativeRef
		if ref.Name, err = r.str(); err != nil {
			return nil, fmt.Errorf("reading native %d: %w", i, err)
		}
		if ref.ArgCount, err = r.u8(); err != nil {
			return nil, fmt.Errorf("reading native %d: %w", i, err)
		}
		if ref.IsAsync, err = r.bool(); err != nil {
			return nil, fmt.Errorf("reading native %d: %w", i, err)
		}
		out = append(out, ref)
	}
	return out, nil
}

func readClasses(r *reader) ([]ClassMeta, error) {
	n, err := r.count(12)
	if err != nil {
		return nil, fmt.Errorf("reading class metadata count: %w", err)
	}
	out := make([]ClassMeta, 0, n)
	for i := 0; i < n; i++ {
		c, err := readClassMeta(r)
		if err != nil {
			return nil, fmt.Errorf("reading class metadata %d: %w", i, err)
		}
		out = append(out, c)
	}
	return out, nil
}

func readClassMeta(r *reader) (ClassMeta, error) {
	var c ClassMeta
	var err error
	if c.Type, err = r.u32(); err != nil {
		return c, err
	}
	nCtor, err := r.count(17)
	if err != nil {
		return c, err
	}
	for k := 0; k < nCtor; k++ {
		var prm CtorParam
		if prm.Name, err = r.str(); err != nil {
			return c, err
		}
		if prm.Type, err = readTypeRef(r, 0); err != nil {
			return c, err
		}
		c.Ctor = append(c.Ctor, prm)
	}
	nFields, err := r.count(18)
	if err != nil {
		return c, err
	}
	for k := 0; k < nFields; k++ {
		var f FieldMeta
		if f.Name, err = r.str(); err != nil {
			return c, err
		}
		if f.Readonly, err = r.bool(); err != nil {
			return c, err
		}
		if f.Type, err = readTypeRef(r, 0); err != nil {
			return c, err
		}
		c.Fields = append(c.Fields, f)
	}
	nSites, err := r.count(24)
	if err != nil {
		return c, err
	}
	for k := 0; k < nSites; k++ {
		var s DecoratorSite
		target, err := r.u8()
		if err != nil {
			return c, err
		}
		s.Target = SiteTarget(target)
		if s.Member, err = r.str(); err != nil {
			return c, err
		}
		if s.Static, err = r.bool(); err != nil {
			return c, err
		}
		if s.Param, err = r.u16(); err != nil {
			return c, err
		}
		if s.Name, err = r.str(); err != nil {
			return c, err
		}
		if s.File, err = r.u32(); err != nil {
			return c, err
		}
		if s.Line, err = r.u32(); err != nil {
			return c, err
		}
		if s.Col, err = r.u32(); err != nil {
			return c, err
		}
		c.Sites = append(c.Sites, s)
	}
	hasProvider, err := r.bool()
	if err != nil {
		return c, err
	}
	if hasProvider {
		if c.Provider, err = readProvider(r); err != nil {
			return c, err
		}
	}
	return c, nil
}

func readProvider(r *reader) (*ProviderInfo, error) {
	p := &ProviderInfo{}
	var err error
	if p.Lifecycle, err = r.u8(); err != nil {
		return nil, err
	}
	if p.Scope, err = r.str(); err != nil {
		return nil, err
	}
	if p.Name, err = r.str(); err != nil {
		return nil, err
	}
	n, err := r.count(4)
	if err != nil {
		return nil, err
	}
	for i := 0; i < n; i++ {
		t, err := r.str()
		if err != nil {
			return nil, err
		}
		p.Tags = append(p.Tags, t)
	}
	if p.Eager, err = r.bool(); err != nil {
		return nil, err
	}
	if n, err = r.count(4); err != nil {
		return nil, err
	}
	for i := 0; i < n; i++ {
		t, err := r.u32()
		if err != nil {
			return nil, err
		}
		p.Provides = append(p.Provides, t)
	}
	if n, err = r.count(10); err != nil {
		return nil, err
	}
	for i := 0; i < n; i++ {
		var d Dep
		kind, err := r.u8()
		if err != nil {
			return nil, err
		}
		d.Kind = DepKind(kind)
		if d.Type, err = r.u32(); err != nil {
			return nil, err
		}
		if d.Name, err = r.str(); err != nil {
			return nil, err
		}
		if d.Optional, err = r.bool(); err != nil {
			return nil, err
		}
		p.Deps = append(p.Deps, d)
	}
	return p, nil
}

func readTypeRef(r *reader, depth int) (TypeRefInfo, error) {
	var t TypeRefInfo
	if depth > MaxTypeRefDepth {
		return t, fmt.Errorf("type descriptor nested deeper than %d levels", MaxTypeRefDepth)
	}
	var err error
	if t.Name, err = r.str(); err != nil {
		return t, err
	}
	kind, err := r.u8()
	if err != nil {
		return t, err
	}
	t.Kind = TypeRefKind(kind)
	if t.Nullable, err = r.bool(); err != nil {
		return t, err
	}
	if t.Class, err = r.u32(); err != nil {
		return t, err
	}
	n, err := r.count(14)
	if err != nil {
		return t, err
	}
	for i := 0; i < n; i++ {
		a, err := readTypeRef(r, depth+1)
		if err != nil {
			return t, err
		}
		t.Args = append(t.Args, a)
	}
	return t, nil
}

// Release returns a copy of p without the debug sections: no columns, no
// locals table and header flag bit 0 clear. What traces need (offset, line and
// file of each entry, and the local names a trap message uses) stays, so the
// copy runs and fails exactly as p does. p itself is not changed.
func (p *Program) Release() *Program {
	out := *p
	out.Flags &^= FlagDebugInfo
	out.Functions = make([]*Function, len(p.Functions))
	for i, f := range p.Functions {
		g := *f
		g.Locals = nil
		g.Upvalues = make([]Upvalue, len(f.Upvalues))
		for k, u := range f.Upvalues {
			u.Name, u.Type = "", ""
			g.Upvalues[k] = u
		}
		g.Lines = make([]Line, len(f.Lines))
		for k, l := range f.Lines {
			l.Col = 0
			g.Lines[k] = l
		}
		out.Functions[i] = &g
	}
	out.Types = make([]TypeInfo, len(p.Types))
	for i, t := range p.Types {
		t.File, t.Line = 0, 0
		out.Types[i] = t
	}
	out.metaIdx = nil
	return &out
}

// fileName is Files[i], or "" (no file) when the table has no such entry.
func (p *Program) fileName(i uint32) string {
	if int(i) < len(p.Files) {
		return p.Files[i]
	}
	return ""
}

// recoverLoad turns a panic of a loader (a crafted image that gets past its
// checks) into an error. dst is cleared so no half-built value escapes.
func recoverLoad[T any](err *error, dst **T) {
	if r := recover(); r != nil {
		*err, *dst = fmt.Errorf("malformed image: %v", r), nil
	}
}

// GlobalStub is a global declared in a .d.tsv: Lib names the declaration
// file, Name the variable as the library's export table calls it.
type GlobalStub struct {
	Index     uint32
	Lib, Name string
}
