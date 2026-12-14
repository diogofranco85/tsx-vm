package vm

import (
	"bytes"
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
	MagicLib   uint32 = 0x4c565354 // "TSVL"
	LibVersion uint16 = 1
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
	// Prog is the library's program.
	Prog *Program
	// Checksum is the hex SHA-256 trailer of the file it was read from.
	Checksum string
}

// LibRef is a name and the index it has in the library's program.
type LibRef struct {
	Name  string
	Index uint32
}

// Marshal serializes the library: header, name, standard modules, declaration
// text, IR text, program image, SHA-256 of everything before it.
func (l *Library) Marshal() ([]byte, error) {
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
	for _, refs := range [][]LibRef{l.Funcs, l.Classes} {
		w.u32(uint32(len(refs)))
		for _, ref := range refs {
			w.str(ref.Name)
			w.u32(ref.Index)
		}
	}
	w.bytes(img)
	sum := sha256.Sum256(w.b)
	return append(w.b, sum[:]...), nil
}

// UnmarshalLibrary parses a .tsvl. The trailer is checked first, and the
// embedded program goes through Unmarshal (every index, opcode and jump);
// Link and Verify then prove it against the consumer.
func UnmarshalLibrary(data []byte) (*Library, error) {
	if len(data) < ChecksumSize+6 {
		return nil, fmt.Errorf("not a .tsvl file: too short")
	}
	r := &reader{b: data}
	magic, _ := r.u32()
	if magic != MagicLib {
		return nil, fmt.Errorf("not a .tsvl file: magic is %#08x, want %#08x", magic, MagicLib)
	}
	version, _ := r.u16()
	if version != LibVersion {
		return nil, fmt.Errorf("unsupported .tsvl version %d, this VM supports %d: rebuild the library with this tsv", version, LibVersion)
	}
	body := data[:len(data)-ChecksumSize]
	if sum := sha256.Sum256(body); !bytes.Equal(sum[:], data[len(body):]) {
		return nil, fmt.Errorf("checksum mismatch (the file was modified or is corrupt)")
	}
	r.b = body
	l := &Library{Checksum: hex.EncodeToString(data[len(body):])}
	var err error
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
	for _, dst := range []*[]LibRef{&l.Funcs, &l.Classes} {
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
	size, err := r.u32()
	if err != nil {
		return nil, err
	}
	img, err := r.bytes(int(size))
	if err != nil {
		return nil, err
	}
	if l.Prog, err = Unmarshal(img); err != nil {
		return nil, fmt.Errorf("the library's program: %w", err)
	}
	for _, ref := range l.Funcs {
		if int(ref.Index) >= len(l.Prog.Functions) {
			return nil, fmt.Errorf("the library exports %q from function %d, which does not exist", ref.Name, ref.Index)
		}
	}
	for _, ref := range l.Classes {
		if ref.Index == 0 || int(ref.Index) >= len(l.Prog.Types) {
			return nil, fmt.Errorf("the library exports class %q from type %d, which does not exist", ref.Name, ref.Index)
		}
	}
	return l, nil
}

// Disassemble prints what a consumer sees of the library (its declarations)
// followed by the disassembly of its program. Bytecode only makes the code
// harder to read, it does not hide it.
func (l *Library) Disassemble() string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "TSX-VM library %s  v%d  checksum sha256:%s\n", l.Name, LibVersion, l.Checksum)
	if len(l.Std) > 0 {
		fmt.Fprintf(&sb, "standard modules: %s\n", strings.Join(l.Std, ", "))
	}
	fmt.Fprintf(&sb, "\n== declarations (%s%s)\n%s", l.Name, ".d.tsv", l.Decl)
	if l.IR != "" {
		fmt.Fprintf(&sb, "\n== generic bodies\n%s", l.IR)
	}
	fmt.Fprintf(&sb, "\n== program\n%s", l.Prog.Disassemble())
	return sb.String()
}
