package compiler

// Destructuring (spec/types.md, "Destructuring"). The parser reads a pattern
// into a BindPat and lowers it at once to the declarations and assignments
// the language already has, reading the parts through PatGet; the checker
// types each PatGet from the source's type, so no opcode is new.

// BindPat is an array pattern `[a, , b = 1, ...rest]` or an object pattern
// `{ x, y: yy, z = 2, ...rest }`.
type BindPat struct {
	Pos   Pos
	Array bool
	Elems []BindElem
	// Rest is the `...rest` element, always last.
	Rest *BindElem
}

// BindElem is one entry of a pattern: a leaf (Leaf is the binding Ident of a
// declaration, or the assignable target of an assignment) or a nested
// pattern.
type BindElem struct {
	Pos Pos
	// Hole is an array pattern's skipped position.
	Hole bool
	// Key is the property an object pattern reads (`x` in `{ x: yy }`).
	Key    string
	KeyPos Pos
	Leaf   Expr
	Sub    *BindPat
	// Default is used when the element is missing.
	Default Expr
}

type patKind uint8

const (
	patIndex    patKind = iota // `[a]`: element Index
	patKey                     // `{ a }`: field Key
	patRestElem                // `[, ...r]`: the elements from Index on
	patRestKey                 // `{ a, ...r }`: the fields but Except
)

// PatGet reads one part of the value of the hidden variable Src. The checker
// picks the lowering from Src's type and stores it in Info.Desugar.
type PatGet struct {
	Pos    Pos
	PatPos Pos // the pattern it belongs to, where errors about the source go
	Src    string
	Kind   patKind
	Index  int
	Key    string
	KeyPos Pos
	// Default is used when the part is missing.
	Default Expr
	Except  []string
}

func (e *PatGet) Position() Pos { return e.Pos }
func (*PatGet) exprNode()       {}
