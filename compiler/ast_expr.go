package compiler

// Expressions added by stage 20: block and `if` expressions, the `?`
// propagation, `match`, named arguments' patterns and their nodes. See
// spec/types.md section 12.

// BlockExpr is `do { stmts; value }`, the TC39 do-expression: its statements
// run in a scope of their own and the last expression is its value. A pipe
// step `a |> f(%)` is the same node, with the topic as its one declaration.
type BlockExpr struct {
	Pos   Pos
	Block *Block
	Value Expr
	// Void allows a void value: the block binds the destructured parameters
	// of an arrow whose body is an expression.
	Void bool
}

// Pipe is the Hack-style `left |> right`: right is evaluated with `%`, the
// topic, bound to the value of left.
type Pipe struct {
	Pos         Pos
	Left, Right Expr
}

func (e *Pipe) Position() Pos { return e.Pos }
func (*Pipe) exprNode()       {}

// TryExpr is the postfix `expr?`: it unwraps a Result's value, or returns
// its error from the enclosing function. The checker lowers it into a
// BlockExpr (Info.Desugar).
type TryExpr struct {
	Pos     Pos
	Operand Expr
}

// Match is `match (Subject) { when pattern [if (guard)]: body ... default: body }`.
type Match struct {
	Pos     Pos
	Subject Expr
	Arms    []*MatchArm
}

// MatchArm is one `when` arm; Pat is nil for `default`.
type MatchArm struct {
	Pos   Pos
	Pat   Pattern
	Guard Expr
	Body  Expr
}

// Pattern is a `when` pattern.
type Pattern interface {
	Node
	patNode()
}

// PBind binds the value it meets to Name; it matches anything.
type PBind struct {
	Pos  Pos
	Name string
}

// PLit matches a literal: a number, string, boolean or null.
type PLit struct {
	Pos   Pos
	Value Expr
}

// PQual is `Enum.Member`, or `Enum.Variant(patterns)` for a data enum.
type PQual struct {
	Pos    Pos
	Enum   string
	Member string
	Call   bool
	Args   []Pattern
}

// PProp is one `name` or `name: pattern` entry of an object pattern.
type PProp struct {
	Pos  Pos
	Name string
	Pat  Pattern
}

// PObject matches an object by its properties; Class, when set, is the
// `instanceof Class` form that also tests the class.
type PObject struct {
	Pos   Pos
	Class string
	Props []PProp
}

// PArray matches a tuple or an array of exactly len(Elems) elements.
type PArray struct {
	Pos   Pos
	Elems []Pattern
}

func (e *BlockExpr) Position() Pos { return e.Pos }
func (e *TryExpr) Position() Pos   { return e.Pos }
func (e *Match) Position() Pos     { return e.Pos }
func (a *MatchArm) Position() Pos  { return a.Pos }
func (p *PBind) Position() Pos     { return p.Pos }
func (p *PLit) Position() Pos      { return p.Pos }
func (p *PQual) Position() Pos     { return p.Pos }
func (p *PObject) Position() Pos   { return p.Pos }
func (p *PArray) Position() Pos    { return p.Pos }

func (*BlockExpr) exprNode() {}
func (*TryExpr) exprNode()   {}
func (*Match) exprNode()     {}
func (*PBind) patNode()      {}
func (*PLit) patNode()       {}
func (*PQual) patNode()      {}
func (*PObject) patNode()    {}
func (*PArray) patNode()     {}

// Spread is `...xs` inside an array literal. The checker lowers the literal
// that holds it to a BlockExpr (Info.Desugar), so codegen never sees it.
type Spread struct {
	Pos     Pos
	Operand Expr
}

func (e *Spread) Position() Pos { return e.Pos }
func (*Spread) exprNode()       {}
