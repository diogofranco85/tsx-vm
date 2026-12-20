package vm

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
)

// A compiled library (.tsvl, stage 39b, spec/bytecode.md "Compiled libraries").
// It carries the library's own program (a complete .tsvc image, with its own
// trailer), the text of its declarations and of its generic bodies, and the
// standard modules its code needs.

// Library file constants.
const (
	MagicLib uint32 = 0x4c565354 // "TSVL"
	// LibVersion is the version written (stage 55b: the unit sections after
	// Generics). UnmarshalLibrary also reads libLegacy, which has none.
	LibVersion uint16 = 4
	libLegacy  uint16 = 3
	// NoInit is Library.Init of a library with no init function.
	NoInit = ^uint32(0)
)

// Library is a decoded .tsvl.
type Library struct {
	// Name is the library's name, as the .d.tsv next to it is called.
	Name string
	// Std lists the standard modules the library's code links ("map", "fs"...,
	// the names of stdlib/modules): a consumer must have them too.
	Std []string
	// Decl is the text of the .d.tsv: the exports with their documentation.
	Decl string
	// IR is the typed intermediate form of the generic exports (their
	// declarations with bodies, no comments): the consumer's compiler
	// monomorphizes them.
	IR string
	// Funcs maps what the declarations name (`add`, `Counter.inc`,
	// `Counter.constructor`) to the function of the program that implements
	// it; Classes the exported classes to their type table entry. Prog.Entry
	// runs the library's own top-level code.
	Funcs   []LibRef
	Classes []LibRef
	// Vars maps the module-level variables the declarations name to their
	// global of the program (stage 55a). Generics lists the generic classes
	// the consumer instantiates from the IR: a type of the library's own
	// instance of one merges with the consumer's of the same name and layout.
	Vars     []LibRef
	Generics []string
	// A unit (stage 55b) is a library that came out of Split. Foreign lists
	// the items of Prog that are only stubs for an item of another unit
	// (function, type or global; Unit, Key name the target); Copies the items
	// that have no owner (a generic instance, an extension, a helper) by Key,
	// so linking merges the copies of the units that use them; IRItems the
	// generic and trait bodies with the position they have in the source;
	// Init the function that holds the unit's top-level code (NoInit: none).
	// A version 3 file has none of these.
	Foreign []ForeignRef
	Copies  []ForeignRef
	IRItems []IRItem
	Init    uint32
	// Version is the container version the library was read from (0 for one
	// that was built in memory).
	Version uint16
	// Prog is the library's program.
	Prog *Program
	// KeyID and Sig are the optional ed25519 signature (stage 39c) over
	// signed: every byte of the file before the signature section.
	KeyID  string
	Sig    []byte
	signed []byte
	// Checksum is the hex SHA-256 trailer of the file it was read from.
	Checksum string
}

// LibRef is a name and the index it has in the library's program.
type LibRef struct {
	Name  string
	Index uint32
}

// ForeignKind says which table of the program a ForeignRef indexes.
type ForeignKind byte

// Foreign kinds.
const (
	ForeignFunc ForeignKind = iota
	ForeignType
	ForeignGlobal
)

// ForeignRef is an item of a unit's program named by its stable key. In
// Library.Foreign it stands for an item that another unit owns: Unit is that
// unit's id and the item is a stub. In Library.Copies Unit is empty.
type ForeignRef struct {
	Kind  ForeignKind
	Index uint32
	Unit  string
	Key   string
	// Check, for a foreign class, is the digest of the layout the unit was
	// compiled against (LayoutDigest); the stub itself carries no layout, so
	// a stub never drags the classes its fields name into the unit.
	Check string
}

// IRItem is one generic, trait or extension declaration kept as text, with the
// line and column (1-based) the text had in its source file, so the code
// compiled from it points at the real place.
type IRItem struct {
	Line, Col uint32
	Text      string
}

// Marshal serializes the library: header, name, standard modules, declaration
// text, IR text, program image, SHA-256 of everything before it.
func (l *Library) Marshal() ([]byte, error) {
	b, err := l.content()
	if err != nil {
		return nil, err
	}
	w := &writer{b: b}
	if len(l.Sig) == 0 {
		w.b = append(w.b, 0)
	} else {
		w.b = append(w.b, 1)
		w.str(l.KeyID)
		w.b = append(w.b, l.Sig...)
	}
	sum := sha256.Sum256(w.b)
	return append(w.b, sum[:]...), nil
}

// KeyID is the short identity of a public key: the first 16 hex digits of
// the SHA-256 of its bytes.
func KeyID(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	return hex.EncodeToString(sum[:8])
}

const sigContext = "TSVL-sig-v1\x00"

// Sign signs the library's content with priv and records the key id.
func (l *Library) Sign(priv ed25519.PrivateKey) error {
	b, err := l.content()
	if err != nil {
		return err
	}
	l.KeyID = KeyID(priv.Public().(ed25519.PublicKey))
	l.Sig = ed25519.Sign(priv, append([]byte(sigContext), b...))
	return nil
}

// SignatureValid reports whether the signature matches pub and the content
// the library was read from.
func (l *Library) SignatureValid(pub ed25519.PublicKey) bool {
	return len(l.Sig) == ed25519.SignatureSize && ed25519.Verify(pub, append([]byte(sigContext), l.signed...), l.Sig)
}

// content is everything the signature covers.
func (l *Library) content() ([]byte, error) {
	l.Prog.Flags |= FlagLibrary
	if err := l.sealStubs(); err != nil {
		return nil, err
	}
	img, err := l.Prog.Marshal()
	if err != nil {
		return nil, err
	}
	w := &writer{}
	w.u32(MagicLib)
	w.u16(LibVersion)
	w.str(l.Name)
	w.u32(uint32(len(l.Std)))
	for _, s := range l.Std {
		w.str(s)
	}
	w.str(l.Decl)
	w.str(l.IR)
	for _, refs := range [][]LibRef{l.Funcs, l.Classes, l.Vars} {
		w.u32(uint32(len(refs)))
		for _, ref := range refs {
			w.str(ref.Name)
			w.u32(ref.Index)
		}
	}
	w.u32(uint32(len(l.Generics)))
	for _, g := range l.Generics {
		w.str(g)
	}
	for _, refs := range [][]ForeignRef{l.Foreign, l.Copies} {
		w.u32(uint32(len(refs)))
		for _, ref := range refs {
			w.b = append(w.b, byte(ref.Kind))
			w.u32(ref.Index)
			w.str(ref.Unit)
			w.str(ref.Key)
			w.str(ref.Check)
		}
	}
	w.u32(uint32(len(l.IRItems)))
	for _, it := range l.IRItems {
		w.u32(it.Line)
		w.u32(it.Col)
		w.str(it.Text)
	}
	w.u32(l.Init)
	w.bytes(img)
	return w.b, nil
}

// size is the number of entries each table a ForeignRef can index has.
func (l *Library) size(k ForeignKind) (int, bool) {
	switch k {
	case ForeignFunc:
		return len(l.Prog.Functions), true
	case ForeignType:
		return len(l.Prog.Types), true
	case ForeignGlobal:
		return len(l.Prog.Globals), true
	}
	return 0, false
}

// checkRefs proves every ForeignRef names an item that exists, and that a
// foreign function is a stub (one RET), once each.
func (l *Library) checkRefs() error {
	seen := map[[2]uint32]bool{}
	for i, ref := range l.Foreign {
		n, ok := l.size(ref.Kind)
		if !ok || int(ref.Index) >= n || (ref.Kind == ForeignType && ref.Index == 0) {
			return fmt.Errorf("foreign reference %d (%q) names item %d of kind %d, which does not exist", i, ref.Key, ref.Index, ref.Kind)
		}
		if seen[[2]uint32{uint32(ref.Kind), ref.Index}] {
			return fmt.Errorf("foreign reference %d (%q) repeats item %d", i, ref.Key, ref.Index)
		}
		seen[[2]uint32{uint32(ref.Kind), ref.Index}] = true
		if ref.Unit == "" || ref.Key == "" {
			return fmt.Errorf("foreign reference %d has no unit or key", i)
		}
		if ref.Kind == ForeignFunc {
			if c := l.Prog.Functions[ref.Index].Code; len(c) != 1 || Opcode(c[0]) != OpRet {
				return fmt.Errorf("foreign reference %d (%q) is function %d, which is not a stub", i, ref.Key, ref.Index)
			}
		}
	}
	for i, ref := range l.Copies {
		if n, ok := l.size(ref.Kind); !ok || int(ref.Index) >= n || ref.Key == "" || ref.Unit != "" {
			return fmt.Errorf("copy %d (%q) is malformed or names item %d of kind %d, which does not exist", i, ref.Key, ref.Index, ref.Kind)
		}
	}
	if l.Init != NoInit && int(l.Init) >= len(l.Prog.Functions) {
		return fmt.Errorf("the init function %d does not exist", l.Init)
	}
	return nil
}

// sealStubs gives each foreign function the one-instruction body a stub is
// serialized with, then checks the references.
func (l *Library) sealStubs() error {
	for _, ref := range l.Foreign {
		if ref.Kind == ForeignFunc && int(ref.Index) < len(l.Prog.Functions) && len(l.Prog.Functions[ref.Index].Code) == 0 {
			l.Prog.Functions[ref.Index].Code = []byte{byte(OpRet)}
		}
	}
	return l.checkRefs()
}

// restoreStubs marks the items the foreign table names the way the compiler
// marks a declaration from a .d.tsv (Stub), which is what Link reads.
func (l *Library) restoreStubs() {
	for _, ref := range l.Foreign {
		switch ref.Kind {
		case ForeignFunc:
			l.Prog.Functions[ref.Index].Stub = ref.Unit
		case ForeignType:
			l.Prog.Types[ref.Index].Stub = ref.Unit
		case ForeignGlobal:
			l.Prog.GlobalStubs = append(l.Prog.GlobalStubs, GlobalStub{Index: ref.Index, Lib: ref.Unit, Name: ref.Key})
		}
	}
}

// UnmarshalLibrary parses a .tsvl. The trailer is checked first, and the
// embedded program goes through Unmarshal (every index, opcode and jump);
// Link and Verify then prove it against the consumer.
func UnmarshalLibrary(data []byte) (lib *Library, err error) {
	defer recoverLoad(&err, &lib)
	if len(data) < ChecksumSize+6 {
		return nil, fmt.Errorf("not a .tsvl file: too short")
	}
	r := &reader{b: data}
	magic, _ := r.u32()
	if magic != MagicLib {
		return nil, fmt.Errorf("not a .tsvl file: magic is %#08x, want %#08x", magic, MagicLib)
	}
	version, _ := r.u16()
	if version != LibVersion && version != libLegacy {
		return nil, fmt.Errorf("unsupported .tsvl version %d, this VM supports %d and %d: rebuild the library with this tsv", version, libLegacy, LibVersion)
	}
	body := data[:len(data)-ChecksumSize]
	if sum := sha256.Sum256(body); !bytes.Equal(sum[:], data[len(body):]) {
		return nil, fmt.Errorf("checksum mismatch (the file was modified or is corrupt)")
	}
	r.b = body
	l := &Library{Checksum: hex.EncodeToString(data[len(body):]), Version: version, Init: NoInit}
	if l.Name, err = r.str(); err != nil {
		return nil, err
	}
	n, err := r.count(4)
	if err != nil {
		return nil, err
	}
	for i := 0; i < n; i++ {
		s, err := r.str()
		if err != nil {
			return nil, err
		}
		l.Std = append(l.Std, s)
	}
	if l.Decl, err = r.str(); err != nil {
		return nil, err
	}
	if l.IR, err = r.str(); err != nil {
		return nil, err
	}
	for _, dst := range []*[]LibRef{&l.Funcs, &l.Classes, &l.Vars} {
		n, err := r.count(8)
		if err != nil {
			return nil, err
		}
		for i := 0; i < n; i++ {
			var ref LibRef
			if ref.Name, err = r.str(); err != nil {
				return nil, err
			}
			if ref.Index, err = r.u32(); err != nil {
				return nil, err
			}
			*dst = append(*dst, ref)
		}
	}
	ng, err := r.count(4)
	if err != nil {
		return nil, err
	}
	for i := 0; i < ng; i++ {
		g, err := r.str()
		if err != nil {
			return nil, err
		}
		l.Generics = append(l.Generics, g)
	}
	if version >= LibVersion {
		if err := l.readUnit(r); err != nil {
			return nil, err
		}
	}
	size, err := r.u32()
	if err != nil {
		return nil, err
	}
	img, err := r.bytes(int(size))
	if err != nil {
		return nil, err
	}
	if l.Prog, err = unmarshal(img, true); err != nil {
		return nil, fmt.Errorf("the library's program: %w", err)
	}
	if err := validateLinkable(l.Prog); err != nil {
		return nil, fmt.Errorf("the library's program: %w", err)
	}
	l.signed = body[:r.i]
	if err := l.readSignature(r); err != nil {
		return nil, err
	}
	if err := l.checkRefs(); err != nil {
		return nil, err
	}
	l.restoreStubs()
	for _, ref := range l.Funcs {
		if int(ref.Index) >= len(l.Prog.Functions) {
			return nil, fmt.Errorf("the library exports %q from function %d, which does not exist", ref.Name, ref.Index)
		}
	}
	for _, ref := range l.Vars {
		if int(ref.Index) >= len(l.Prog.Globals) {
			return nil, fmt.Errorf("the library exports the variable %q from global %d, which does not exist", ref.Name, ref.Index)
		}
	}
	for _, ref := range l.Classes {
		if ref.Index == 0 || int(ref.Index) >= len(l.Prog.Types) {
			return nil, fmt.Errorf("the library exports class %q from type %d, which does not exist", ref.Name, ref.Index)
		}
	}
	return l, nil
}

// readUnit reads the sections version 4 adds (their indexes are checked once
// the program is read).
func (l *Library) readUnit(r *reader) error {
	for _, dst := range []*[]ForeignRef{&l.Foreign, &l.Copies} {
		n, err := r.count(17)
		if err != nil {
			return err
		}
		for i := 0; i < n; i++ {
			var ref ForeignRef
			k, err := r.u8()
			if err != nil {
				return err
			}
			ref.Kind = ForeignKind(k)
			if ref.Index, err = r.u32(); err != nil {
				return err
			}
			if ref.Unit, err = r.str(); err != nil {
				return err
			}
			if ref.Key, err = r.str(); err != nil {
				return err
			}
			if ref.Check, err = r.str(); err != nil {
				return err
			}
			*dst = append(*dst, ref)
		}
	}
	n, err := r.count(12)
	if err != nil {
		return err
	}
	for i := 0; i < n; i++ {
		var it IRItem
		if it.Line, err = r.u32(); err != nil {
			return err
		}
		if it.Col, err = r.u32(); err != nil {
			return err
		}
		if it.Text, err = r.str(); err != nil {
			return err
		}
		l.IRItems = append(l.IRItems, it)
	}
	l.Init, err = r.u32()
	return err
}

// readSignature reads the optional signature section that ends the body.
func (l *Library) readSignature(r *reader) error {
	flag, err := r.u8()
	if err != nil {
		return err
	}
	switch flag {
	case 0:
	case 1:
		if l.KeyID, err = r.str(); err != nil {
			return err
		}
		if l.Sig, err = r.bytes(ed25519.SignatureSize); err != nil {
			return err
		}
	default:
		return fmt.Errorf("bad signature flag %d", flag)
	}
	if r.i != len(r.b) {
		return fmt.Errorf("%d unexpected byte(s) after the library", len(r.b)-r.i)
	}
	return nil
}

// Disassemble prints what a consumer sees of the library (its declarations)
// followed by the disassembly of its program. Bytecode only makes the code
// harder to read, it does not hide it.
func (l *Library) Disassemble() string {
	var sb strings.Builder
	version := l.Version
	if version == 0 {
		version = LibVersion
	}
	fmt.Fprintf(&sb, "TSX-VM library %s  v%d  checksum sha256:%s\n", l.Name, version, l.Checksum)
	if len(l.Sig) > 0 {
		fmt.Fprintf(&sb, "signed by key %s\n", l.KeyID)
	} else {
		sb.WriteString("not signed\n")
	}
	if len(l.Std) > 0 {
		fmt.Fprintf(&sb, "standard modules: %s\n", strings.Join(l.Std, ", "))
	}
	if len(l.Foreign)+len(l.Copies) > 0 || l.Init != NoInit || len(l.IRItems) > 0 {
		l.disassembleUnit(&sb)
	}
	fmt.Fprintf(&sb, "\n== declarations (%s%s)\n%s", l.Name, ".d.tsv", l.Decl)
	if l.IR != "" {
		fmt.Fprintf(&sb, "\n== generic bodies\n%s", l.IR)
	}
	fmt.Fprintf(&sb, "\n== program\n%s", l.Prog.Disassemble())
	return sb.String()
}

// disassembleUnit prints the unit sections: the foreign table, the copies, the
// generic items and the init function.
func (l *Library) disassembleUnit(sb *strings.Builder) {
	kinds := [...]string{"function", "type", "global"}
	name := func(r ForeignRef) string {
		if int(r.Kind) < len(kinds) {
			return kinds[r.Kind]
		}
		return fmt.Sprintf("kind %d", r.Kind)
	}
	sb.WriteString("\n== unit\n")
	if l.Init != NoInit {
		fmt.Fprintf(sb, "init: function %d\n", l.Init)
	}
	fmt.Fprintf(sb, "foreign (%d):\n", len(l.Foreign))
	for _, r := range l.Foreign {
		fmt.Fprintf(sb, "  %s %d -> %s %s\n", name(r), r.Index, r.Unit, r.Key)
	}
	fmt.Fprintf(sb, "copies (%d):\n", len(l.Copies))
	for _, r := range l.Copies {
		fmt.Fprintf(sb, "  %s %d %s\n", name(r), r.Index, r.Key)
	}
	fmt.Fprintf(sb, "generic items (%d):\n", len(l.IRItems))
	for _, it := range l.IRItems {
		fmt.Fprintf(sb, "  %d:%d %s\n", it.Line, it.Col, strings.SplitN(it.Text, "\n", 2)[0])
	}
}
