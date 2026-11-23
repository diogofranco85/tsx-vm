package compiler

import "strings"

// Type is a TSX-VM type: a primitive, optionally made nullable with
// nullBit. `T | null` is the only union so far; Type becomes a struct when
// general unions, arrays and generics arrive (see spec/types.md).
type Type int

// nullBit marks `T | null`. TypeNull itself never carries it.
const nullBit Type = 1 << 8

const (
	TypeInvalid Type = iota
	// TypeNumber is IEEE-754 float64, exactly like TypeScript's number.
	TypeNumber
	// TypeI32 and TypeI64 are explicit two's-complement integers. They are
	// opt-in: no expression produces them without an annotation or a
	// conversion, so `7 / 2` stays 3.5.
	TypeI32
	TypeI64
	TypeBool
	TypeString
	TypeNull
	TypeVoid
)

var typeNames = map[Type]string{
	TypeInvalid: "<invalid>",
	TypeNumber:  "number",
	TypeI32:     "i32",
	TypeI64:     "i64",
	TypeBool:    "boolean",
	TypeString:  "string",
	TypeNull:    "null",
	TypeVoid:    "void",
}

func (t Type) String() string {
	if t&nullBit != 0 {
		return typeNames[t&^nullBit] + " | null"
	}
	return typeNames[t]
}

// OrNull is `t | null`.
func (t Type) OrNull() Type {
	if t == TypeNull || t == TypeVoid || t == TypeInvalid {
		return t
	}
	return t | nullBit
}

// NonNull drops `| null`; on any other type it is the identity.
func (t Type) NonNull() Type { return t &^ nullBit }

// IsNullable reports a `T | null` type. The type `null` alone is not
// nullable in this sense: it has no non-null part to narrow to.
func (t Type) IsNullable() bool { return t&nullBit != 0 }

// assignable reports whether a value of type from can be stored where to is
// expected. Without coercions, the only widening is into `T | null`.
func assignable(from, to Type) bool {
	return from == to || (to.IsNullable() && (from == TypeNull || from == to.NonNull()))
}

// IsNumeric reports whether arithmetic applies to the type.
func (t Type) IsNumeric() bool {
	return t == TypeNumber || t == TypeI32 || t == TypeI64
}

// IsInteger reports whether the type is one of the explicit integer types,
// which trap on division by zero and wrap on overflow.
func (t Type) IsInteger() bool {
	return t == TypeI32 || t == TypeI64
}

// builtinTypes maps the built-in type names to their Type.
var builtinTypes = map[string]Type{
	"number": TypeNumber, "i32": TypeI32, "i64": TypeI64,
	"boolean": TypeBool, "string": TypeString,
	"null": TypeNull, "void": TypeVoid,
}

// TypeName is one name in a written type: a built-in or an alias.
type TypeName struct {
	Pos  Pos
	Name string
}

// TypeNode is a type annotation as written, `A | B | ...`. The checker
// resolves it, because an alias may be declared after its first use.
type TypeNode struct {
	Pos   Pos
	Names []TypeName
}

func (n *TypeNode) String() string {
	parts := make([]string, len(n.Names))
	for i, tn := range n.Names {
		parts[i] = tn.Name
	}
	return strings.Join(parts, " | ")
}

// isVoid reports a bare `void`, the only place void may appear.
func (n *TypeNode) isVoid() bool { return len(n.Names) == 1 && n.Names[0].Name == "void" }

// Pos is a source position attached to every node, used by diagnostics and by
// the bytecode line table.
type Pos struct {
	Line int
	Col  int
}

func posOf(t Token) Pos { return Pos{Line: t.Line, Col: t.Col} }

// Node is any AST node.
type Node interface {
	Position() Pos
}

// Expr is an expression node.
type Expr interface {
	Node
	exprNode()
}

// Stmt is a statement node.
type Stmt interface {
	Node
	stmtNode()
}

// --- Expressions ---

// NumberLit is a numeric literal. There is one literal node because `number`
// is float64: `1` and `1.0` are the same value, and `0xFF` is 255.
type NumberLit struct {
	Pos   Pos
	Value float64
}

// BoolLit is `true` or `false`.
type BoolLit struct {
	Pos   Pos
	Value bool
}

// StringLit is a string literal with escapes already resolved.
type StringLit struct {
	Pos   Pos
	Value string
}

// BigIntLit is an `n`-suffixed literal; Value holds its decimal digits.
type BigIntLit struct {
	Pos   Pos
	Value string
}

// TemplateLit is a template string. Quasis are the cooked text chunks and
// always number one more than Exprs: `a${x}b` is ["a", "b"] around [x].
type TemplateLit struct {
	Pos    Pos
	Quasis []string
	Exprs  []Expr
}

// NullLit is `null`, the only empty value in the language.
type NullLit struct {
	Pos Pos
}

// Ident is a reference to a variable, parameter or function.
type Ident struct {
	Pos  Pos
	Name string
}

// Unary is a prefix operator: `!` or `-`.
type Unary struct {
	Pos     Pos
	Op      TokenKind
	Operand Expr
}

// Binary is an infix operator. Logical `&&` and `||` are Binary too; codegen
// short-circuits them with jumps.
type Binary struct {
	Pos         Pos
	Op          TokenKind
	Left, Right Expr
}

// Assign is `target = value`. The target is always an Ident in the MVP.
// Compound forms arrive desugared: `x += e` is `x = x + e`.
type Assign struct {
	Pos    Pos
	Target *Ident
	Value  Expr
}

// Call is a function call. Callee is an Ident because the MVP has no first
// class functions; keeping the field as Expr would promise a feature that does
// not exist.
type Call struct {
	Pos    Pos
	Callee *Ident
	Args   []Expr
}

func (e *NumberLit) Position() Pos   { return e.Pos }
func (e *NullLit) Position() Pos     { return e.Pos }
func (e *BigIntLit) Position() Pos   { return e.Pos }
func (e *TemplateLit) Position() Pos { return e.Pos }
func (e *BoolLit) Position() Pos     { return e.Pos }
func (e *StringLit) Position() Pos   { return e.Pos }
func (e *Ident) Position() Pos       { return e.Pos }
func (e *Unary) Position() Pos       { return e.Pos }
func (e *Binary) Position() Pos      { return e.Pos }
func (e *Assign) Position() Pos      { return e.Pos }
func (e *Call) Position() Pos        { return e.Pos }

func (*NumberLit) exprNode()   {}
func (*NullLit) exprNode()     {}
func (*BigIntLit) exprNode()   {}
func (*TemplateLit) exprNode() {}
func (*BoolLit) exprNode()     {}
func (*StringLit) exprNode()   {}
func (*Ident) exprNode()       {}
func (*Unary) exprNode()       {}
func (*Binary) exprNode()      {}
func (*Assign) exprNode()      {}
func (*Call) exprNode()        {}

// --- Statements ---

// VarDecl is a `let` or `const` declaration. Declared is nil when the
// annotation is omitted, so the checker infers it from Value.
type VarDecl struct {
	Pos      Pos
	Name     string
	NamePos  Pos
	Declared *TypeNode
	Value    Expr
	IsConst  bool
}

// Block is `{ ... }` and introduces a lexical scope.
type Block struct {
	Pos   Pos
	Stmts []Stmt
}

// If is `if (Cond) Then [else Else]`. Else is nil when absent.
type If struct {
	Pos  Pos
	Cond Expr
	Then Stmt
	Else Stmt
}

// While is `while (Cond) Body`.
type While struct {
	Pos  Pos
	Cond Expr
	Body Stmt
}

// For is the classic three-clause `for`. Any clause may be nil. Init, when
// present, is a VarDecl or ExprStmt; its scope wraps Cond, Post and Body.
type For struct {
	Pos  Pos
	Init Stmt
	Cond Expr
	Post Expr
	Body Stmt
}

// Return is `return [Value];`. Value is nil for a void return.
type Return struct {
	Pos   Pos
	Value Expr
}

// Break is `break;`.
type Break struct{ Pos Pos }

// Continue is `continue;`.
type Continue struct{ Pos Pos }

// ExprStmt is an expression used as a statement; its value is discarded.
type ExprStmt struct {
	Pos  Pos
	Expr Expr
}

func (s *VarDecl) Position() Pos  { return s.Pos }
func (s *Block) Position() Pos    { return s.Pos }
func (s *If) Position() Pos       { return s.Pos }
func (s *While) Position() Pos    { return s.Pos }
func (s *For) Position() Pos      { return s.Pos }
func (s *Return) Position() Pos   { return s.Pos }
func (s *Break) Position() Pos    { return s.Pos }
func (s *Continue) Position() Pos { return s.Pos }
func (s *ExprStmt) Position() Pos { return s.Pos }

func (*VarDecl) stmtNode()  {}
func (*Block) stmtNode()    {}
func (*If) stmtNode()       {}
func (*While) stmtNode()    {}
func (*For) stmtNode()      {}
func (*Return) stmtNode()   {}
func (*Break) stmtNode()    {}
func (*Continue) stmtNode() {}
func (*ExprStmt) stmtNode() {}

// --- Declarations ---

// Param is a function parameter.
type Param struct {
	Pos  Pos
	Name string
	Type *TypeNode
}

func (p *Param) Position() Pos { return p.Pos }

// FuncDecl is a top-level function declaration.
type FuncDecl struct {
	Pos     Pos
	Name    string
	Params  []Param
	Result  *TypeNode // nil only for the synthesized module function
	Body    *Block
	NamePos Pos
}

func (d *FuncDecl) Position() Pos { return d.Pos }

// AliasDecl is `type Name = T`, allowed at the top level.
type AliasDecl struct {
	Pos     Pos
	Name    string
	NamePos Pos
	Type    *TypeNode
}

func (d *AliasDecl) Position() Pos { return d.Pos }

// File is a parsed source file. Stmts are the top-level statements, in order;
// they become the synthesized entry function `<module>`.
type File struct {
	Name    string
	Funcs   []*FuncDecl
	Aliases []*AliasDecl
	Stmts   []Stmt
}
