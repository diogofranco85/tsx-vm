package compiler

import (
	"math"
	"strings"

	"github.com/diogofranco85/tsx-vm/vm"
)

// Enums, literal types, general unions, typeof, discriminated unions,
// switch and never (stage 9c). See spec/types.md §4.

var typeOfKinds = map[string]vm.TypeofKind{
	"string": vm.TypeofString, "number": vm.TypeofNumber, "bigint": vm.TypeofBigint,
	"boolean": vm.TypeofBoolean, "object": vm.TypeofObject, "function": vm.TypeofFunction,
}

// TypeOfTest is a checked `typeof x === "kind"`: codegen evaluates Operand
// and tests its kind.
type TypeOfTest struct {
	Operand Expr
	Kind    vm.TypeofKind
}

// typeofOnlyInComparison is the diagnostic for a bare `typeof x`.
var typeofOnlyInComparison = rejected["typeof"]

// typeOfKind is what JavaScript's typeof gives for a value of the
// non-union type p. null is "object", as in JavaScript.
func typeOfKind(p Type) vm.TypeofKind {
	if p.IsLiteral() {
		p = p.litBase()
	}
	switch {
	case p == TypeString:
		return vm.TypeofString
	case p == TypeNumber || p == TypeI32 || p == TypeI64:
		return vm.TypeofNumber
	case p == TypeBigInt:
		return vm.TypeofBigint
	case p == TypeBool:
		return vm.TypeofBoolean
	case p.IsFunc():
		return vm.TypeofFunction
	}
	return vm.TypeofObject
}

// --- enums ---

// declareEnums creates every enum's members and type. A numeric member
// counts up from 0 or from the member before it; a string member needs its
// literal, and so does the member after it.
func (c *checker) declareEnums(f *File) error {
	for _, d := range f.Enums {
		if err := c.claimEnumName(f, d); err != nil {
			return err
		}
		e := &enumInfo{name: d.Name, members: map[string]Type{}}
		if err := c.declareDataEnum(d, e); err != nil {
			return err
		}
		if e.variants != nil {
			c.enums[d.Name] = e
			continue
		}
		next, numeric := 0.0, true
		seen := map[Type]bool{}
		var all []Type
		for i, m := range d.Members {
			if _, dup := e.members[m.Name]; dup {
				return c.errAt(m.Pos, "duplicate enum member %q", m.Name)
			}
			l := litInfo{base: TypeNumber, enum: e, name: m.Name, order: i}
			switch v := m.Value.(type) {
			case nil:
				if !numeric {
					return c.errAt(m.Pos, "enum member %q needs an initializer, because the member before it is a string", m.Name)
				}
				l.num = next
			case *NumberLit:
				l.num, numeric = v.Value, true
			case *StringLit:
				l.base, l.str, numeric = TypeString, v.Value, false
			default:
				return c.errAt(m.Value.Position(), "enum member %q must be initialized with a number or string literal", m.Name)
			}
			next = l.num + 1
			t := literalType(l)
			e.members[m.Name] = t
			e.names = append(e.names, m.Name)
			if !seen[t] {
				seen[t] = true
				all = append(all, t)
			}
		}
		e.count = len(all)
		e.typ = UnionOf(all)
		c.enums[d.Name] = e
	}
	return nil
}

func (c *checker) claimEnumName(f *File, d *EnumDecl) error {
	if _, isBuiltin := builtinTypes[d.Name]; isBuiltin {
		return c.errAt(d.NamePos, "cannot redeclare the built-in type %q", d.Name)
	}
	_, isAlias := c.aliases[d.Name]
	_, isNamed := c.named[d.Name]
	_, isEnum := c.enums[d.Name]
	if isAlias || isNamed || isEnum {
		return c.errAt(d.NamePos, "type %q is already declared", d.Name)
	}
	for _, fn := range f.Funcs {
		if fn.Name == d.Name {
			return c.errAt(fn.NamePos, "%q is already declared as an enum", d.Name)
		}
	}
	if isGlobalName(d.Name) {
		return c.errAt(d.NamePos, "cannot redeclare the builtin %q", d.Name)
	}
	return nil
}

// enumOf resolves an identifier naming an enum, unless a variable shadows
// it.
func (c *checker) enumOf(e Expr) (*enumInfo, bool) {
	name, ok := c.nameOf(e)
	if !ok {
		return nil, false
	}
	if id, plain := e.(*Ident); plain {
		if _, isVar := c.scope.lookup(id.Name); isVar {
			return nil, false
		}
	}
	en, ok := c.enums[name]
	return en, ok
}

// enumMember checks `E.A`, a constant of E's member type.
func (c *checker) enumMember(m *Member, e *enumInfo) (Type, error) {
	if e.variants != nil {
		return c.variantValue(m, e)
	}
	t, ok := e.members[m.Name]
	if !ok {
		return TypeInvalid, c.noProperty(m, "enum '"+e.name+"'")
	}
	c.lower(m, &Lowering{Lit: t})
	return t, nil
}

// inferred is the type a declaration infers from a value of type t: an
// enum member widens to its enum, as `let d = Dir.Up` is a Dir in TS.
func inferred(t Type) Type {
	if !hasLiteral(t) {
		return t
	}
	var out []Type
	for _, p := range t.parts() {
		if p.IsLiteral() && p.lit().enum != nil {
			p = p.lit().enum.typ
		}
		out = append(out, p)
	}
	return UnionOf(out)
}

// constOf is the literal type of a constant expression: a literal or an
// enum member.
func (c *checker) constOf(e Expr) (Type, bool) {
	if t, ok := literalNode(e); ok {
		return t, true
	}
	if l, ok := c.info.Lowered[e]; ok && l.Lit != TypeInvalid {
		return l.Lit, true
	}
	return TypeInvalid, false
}

// --- unions ---

// checkUnion rejects the unions the VM could not take apart: number, i32
// and i64 are all "number" to typeof, so nothing could narrow them.
func (c *checker) checkUnion(n *TypeNode, u Type) error {
	var numeric []Type
	for _, p := range u.parts() {
		if w := widen(p); typeOfKind(w) == vm.TypeofNumber && !containsType(numeric, w) {
			numeric = append(numeric, w)
		}
	}
	if len(numeric) > 1 {
		return c.errAt(n.Pos, "union type '%s' is not supported: %s and %s are both \"number\" to typeof, so nothing could tell them apart",
			n, numeric[0], numeric[1])
	}
	return nil
}

// comparedSides checks both sides of === or !==. A literal on one side
// takes its literal type when the other side's type lists it.
func (c *checker) comparedSides(b *Binary) (Type, Type, error) {
	left, err := c.expr(b.Left)
	if err != nil {
		return TypeInvalid, TypeInvalid, err
	}
	right, err := c.expect(b.Right, left)
	if err != nil {
		return TypeInvalid, TypeInvalid, err
	}
	// Against a literal union a literal is its literal type even when the
	// union lacks it, so `k === "c"` on `"a" | "b"` is seen to be false.
	if lt, ok := literalNode(b.Right); ok && finite(left.NonNull()) && widen(left.NonNull()) == lt.litBase() {
		right = lt
		c.info.Types[b.Right] = lt
	}
	if lt, ok := literalNode(b.Left); ok && (containsType(right.parts(), lt) ||
		(finite(right.NonNull()) && widen(right.NonNull()) == lt.litBase())) {
		left = lt
		c.info.Types[b.Left] = lt
	}
	return left, right, nil
}

// comparable checks that === can compare non-null values of these types: an
// identity comparison of related references, or one typed comparison of a
// single primitive base. Two literal sets with no value in common are a
// comparison whose answer is already known.
func (c *checker) comparable(at Pos, op string, left, right Type) error {
	l, r := left.NonNull(), right.NonNull()
	if l.isRef() && r.isRef() {
		if l == r || (l.isObjectish() && r.isObjectish() && (assignable(l, r) || assignable(r, l))) {
			return nil
		}
		return c.errAt(at, "operator '%s' cannot be applied to %s and %s", op, left, right)
	}
	lw, rw := widen(l), widen(r)
	for _, t := range []Type{lw, rw} {
		if t.IsUnion() {
			return c.errAt(at, "operator '%s' cannot be applied to the union %s; narrow it first", op, t)
		}
	}
	if lw != rw {
		return c.errAt(at, "operator '%s' cannot be applied to %s and %s", op, left, right)
	}
	if finite(l) && finite(r) && !overlaps(l, r) && c.cur == nil {
		return c.errAt(at, "this comparison is always %v: %s and %s have no value in common", op == "!==", left, right)
	}
	return nil
}

// overlaps reports two literal sets sharing a value.
func overlaps(a, b Type) bool {
	for _, p := range a.parts() {
		for _, q := range b.parts() {
			if sameValue(p, q) {
				return true
			}
		}
	}
	return false
}

// isTypeof reports a `typeof x` operand.
func isTypeof(e Expr) bool {
	u, ok := e.(*Unary)
	return ok && u.Op == KwTypeof
}

// typeofTest checks `typeof x === "kind"`, the only place typeof may
// appear (spec/types.md §11).
func (c *checker) typeofTest(b *Binary) (Type, error) {
	u, other := b.Left, b.Right
	if !isTypeof(u) {
		u, other = other, u
	}
	if isTypeof(other) {
		return TypeInvalid, c.errAt(b.Pos, "compare 'typeof x' with a string literal, not with another 'typeof'")
	}
	lit, ok := other.(*StringLit)
	if !ok {
		return TypeInvalid, c.errAt(other.Position(), "'typeof x' can only be compared with a string literal such as \"string\"")
	}
	kind, ok := typeOfKinds[lit.Value]
	if !ok {
		return TypeInvalid, c.errAt(lit.Pos,
			"%q is not a typeof result in TSX-VM; use \"string\", \"number\", \"bigint\", \"boolean\", \"object\" or \"function\"",
			lit.Value)
	}
	operand := u.(*Unary).Operand
	t, err := c.expr(operand)
	if err != nil {
		return TypeInvalid, err
	}
	if t == TypeVoid {
		return TypeInvalid, c.errAt(operand.Position(), "'typeof' cannot test a void value")
	}
	c.info.Types[u] = TypeString
	c.info.Types[lit] = TypeString
	if len(typeofSplit(t, kind, true)) == 0 && c.cur == nil {
		return TypeInvalid, c.errAt(b.Pos, "this comparison is always %v: a value of type %s is never a %q",
			b.Op == PuncStrictNe, t, lit.Value)
	}
	c.info.TypeOfs[b] = TypeOfTest{Operand: operand, Kind: kind}
	return TypeBool, nil
}

// typeofSplit lists the parts of t whose typeof is kind (match) or is not.
func typeofSplit(t Type, kind vm.TypeofKind, match bool) []Type {
	var out []Type
	for _, p := range t.parts() {
		if (typeOfKind(p) == kind) == match {
			out = append(out, p)
		}
	}
	return out
}

// unionFact is what a comparison proves about a variable beyond null:
// `typeof x === "k"`, `x === literal` on a literal union, and
// `x.kind === literal` on a discriminated union of objects, which narrows x.
// isEq says the comparison is known to be true (x equals) or false.
func (c *checker) unionFact(b *Binary, isEq bool) (*symbol, Type, bool) {
	if tt, ok := c.info.TypeOfs[b]; ok {
		sym, ok := c.plainVar(tt.Operand)
		if !ok {
			return nil, TypeInvalid, false
		}
		return sym, UnionOf(typeofSplit(c.flowType(sym), tt.Kind, isEq)), true
	}
	for _, pair := range [][2]Expr{{b.Left, b.Right}, {b.Right, b.Left}} {
		lit, ok := c.constOf(pair[1])
		if !ok {
			continue
		}
		if sym, ok := c.plainVar(pair[0]); ok && hasLiteral(c.flowType(sym)) {
			return sym, UnionOf(literalSplit(c.flowType(sym), lit, isEq)), true
		}
		if sym, prop, ok := c.discriminant(pair[0]); ok {
			return sym, UnionOf(discriminantSplit(c.flowType(sym), prop, lit, isEq)), true
		}
	}
	return nil, TypeInvalid, false
}

func hasLiteral(t Type) bool {
	for _, p := range t.parts() {
		if p.IsLiteral() {
			return true
		}
	}
	return false
}

// plainVar resolves an identifier to its variable.
func (c *checker) plainVar(e Expr) (*symbol, bool) {
	id, ok := e.(*Ident)
	if !ok {
		return nil, false
	}
	return c.scope.lookup(id.Name)
}

// discriminant recognizes `x.prop` on a variable whose type is a union of
// objects, every one with the property.
func (c *checker) discriminant(e Expr) (*symbol, string, bool) {
	m, ok := e.(*Member)
	if !ok || m.Optional {
		return nil, "", false
	}
	sym, ok := c.plainVar(m.Object)
	if !ok {
		return nil, "", false
	}
	t := c.flowType(sym)
	if !t.IsObject() && !t.IsUnion() || t.IsNullable() || !t.isObjectish() {
		return nil, "", false
	}
	for _, p := range t.parts() {
		if _, ok := propType(p, m.Name); !ok {
			return nil, "", false
		}
	}
	return sym, m.Name, true
}

// propType is the type of a public property of an object or class type.
func propType(t Type, name string) (Type, bool) {
	if t.IsClass() {
		f := t.obj().class.field(name)
		if f == nil || f.access != "" {
			return TypeInvalid, false
		}
		return f.typ, true
	}
	if !t.IsObject() {
		return TypeInvalid, false
	}
	mem, ok := t.obj().member(name)
	return mem.Type, ok && !mem.Method
}

// mayEqual and mayDiffer say whether a value of the non-union type p can
// equal, or differ from, the literal lit.
func mayEqual(p, lit Type) bool {
	if p.IsLiteral() {
		return sameValue(p, lit)
	}
	return p == lit.litBase()
}

func mayDiffer(p, lit Type) bool { return !p.IsLiteral() || !sameValue(p, lit) }

// literalSplit keeps the parts of t that may equal lit (isEq) or differ.
func literalSplit(t, lit Type, isEq bool) []Type {
	var out []Type
	for _, p := range t.parts() {
		if (isEq && mayEqual(p, lit)) || (!isEq && mayDiffer(p, lit)) {
			out = append(out, p)
		}
	}
	return out
}

// discriminantSplit keeps the members of t whose property may equal lit
// (isEq) or differ from it.
func discriminantSplit(t Type, prop string, lit Type, isEq bool) []Type {
	var out []Type
	for _, m := range t.parts() {
		pt, _ := propType(m, prop)
		if len(literalSplit(pt, lit, isEq)) > 0 {
			out = append(out, m)
		}
	}
	return out
}

// unionMember reads a property every member of a union of objects has,
// through a read-only structural view of that property: `s.kind` on
// `Circle | Square`. Its type is the union of the members' types.
func (c *checker) unionMember(m *Member, t Type) (Type, error) {
	var ts []Type
	for _, p := range t.parts() {
		pt, ok := propType(p, m.Name)
		if !ok {
			return TypeInvalid, c.errAt(m.NamePos,
				"cannot read '%s' of the union %s; narrow it with 'instanceof' or a discriminant first", m.Name, t)
		}
		ts = append(ts, pt)
	}
	pt := UnionOf(ts)
	view := ObjectOf([]member{{Name: m.Name, Type: pt, Readonly: true}})
	c.info.Access[m] = &Access{Kind: AccProp, Type: view, Slot: 0}
	return pt, nil
}

// pickMember chooses the object type of union want that an object literal
// describes: the first whose properties it has exactly, with each literal
// value fitting (so `{ kind: "circle", r: 1 }` picks Circle).
func (c *checker) pickMember(x *ObjectLit, want Type) (Type, bool) {
	for _, m := range want.parts() {
		if !m.IsObject() {
			continue
		}
		fits := true
		given := map[string]bool{}
		for _, p := range x.Props {
			given[p.Name] = true
			mem, ok := m.obj().member(p.Name)
			if lt, isLit := literalNode(p.Value); ok && isLit {
				ok = assignable(lt, mem.Type) || containsType(mem.Type.parts(), lt.litBase())
			}
			fits = fits && ok
		}
		for _, mem := range m.obj().members {
			fits = fits && (given[mem.Name] || mem.Optional)
		}
		if fits {
			return m, true
		}
	}
	return TypeInvalid, false
}

// --- switch ---

// switchDomain describes what a switch distinguishes: the parts of the
// scrutinee (a plain variable or any expression), or the members of the
// object whose property is switched on.
type switchDomain struct {
	sym   *symbol // the narrowed variable, or nil
	prop  string  // the discriminant property, for `switch (x.prop)`
	parts []Type
}

// keys lists the literals a domain part takes, or nil when it may take
// other values too (a plain string, say), so no set of cases covers it.
func (d switchDomain) keys(p Type) []Type {
	k := p
	if d.prop != "" {
		k, _ = propType(p, d.prop)
	}
	if k == TypeBool {
		return []Type{literalType(litInfo{base: TypeBool}), literalType(litInfo{base: TypeBool, b: true})}
	}
	if !finite(k) {
		return nil
	}
	return k.parts()
}

// narrowed is the type of the domain parts the literals in lits may select.
func (d switchDomain) narrowed(lits []Type) Type {
	var out []Type
	for _, p := range d.parts {
		ks := d.keys(p)
		if ks == nil {
			out = append(out, p)
			continue
		}
		if p == TypeBool && d.prop == "" {
			// A boolean scrutinee narrows to the literals that select it.
			for _, k := range ks {
				if containsValue(lits, k) {
					out = append(out, k)
				}
			}
			continue
		}
		hit := false
		for _, k := range ks {
			for _, l := range lits {
				hit = hit || sameValue(k, l)
			}
		}
		if hit {
			out = append(out, p)
		}
	}
	return UnionOf(out)
}

// remaining lists the parts some literal of keys leaves uncovered, and those
// uncovered literals.
func (d switchDomain) remaining(covered []Type) ([]Type, []Type) {
	var parts, missing []Type
	for _, p := range d.parts {
		ks := d.keys(p)
		left := ks == nil
		for _, k := range ks {
			if !containsValue(covered, k) {
				left = true
				if !containsValue(missing, k) {
					missing = append(missing, k)
				}
			}
		}
		if left {
			parts = append(parts, p)
		}
	}
	return parts, missing
}

func containsValue(ts []Type, lit Type) bool {
	for _, t := range ts {
		if sameValue(t, lit) {
			return true
		}
	}
	return false
}

func listMissing(missing []Type) string {
	parts := make([]string, len(missing))
	for i, m := range missing {
		parts[i] = m.String()
	}
	return strings.Join(parts, ", ")
}

// missingInfo remembers, for a variable narrowed by a non-exhaustive switch,
// what the switch missed while the variable keeps that type, so `const _:
// never = x` can say it.
type missingInfo struct {
	typ  Type
	desc string
}

// switchStmt checks a switch. Each clause is a scope of its own, narrowed
// to the values that select it. A clause reached by falling through is
// selected by its own case and by those of the clauses that fall into it,
// so it gets the union of their narrowings; a body that may assign the
// variable, or a case that is not a constant, voids that.
func (c *checker) switchStmt(x *Switch) error {
	st, err := c.expr(x.Disc)
	if err != nil {
		return err
	}
	if st.IsNullable() {
		return c.errAt(x.Disc.Position(), "%s is possibly null; check it with '!== null' before 'switch'", describeExpr(x.Disc))
	}
	base := widen(st)
	if base.IsUnion() || base.isRef() || base == TypeNull || base == TypeNever {
		return c.errAt(x.Disc.Position(),
			"'switch' needs a number, string, boolean, enum or literal union, found %s", st)
	}
	c.info.SwitchBase[x] = base
	dom := c.domainOf(x.Disc, st)
	var covered, group []Type
	tainted, open := false, false
	c.fn.switchDepth++
	defer func() { c.fn.switchDepth-- }()
	for i, cl := range x.Cases {
		if !open {
			group, tainted = nil, false
		} else if dom.sym != nil && c.mayAssign(dom.sym, x.Cases[i-1].Body) {
			tainted = true
		}
		if cl.Test != nil {
			lit, err := c.caseTest(cl, st, covered)
			if err != nil {
				return err
			}
			if lit == TypeInvalid {
				tainted = true
			} else {
				covered = append(covered, lit)
				group = append(group, lit)
			}
		}
		if err := c.caseBody(x, cl, dom, group, tainted); err != nil {
			return err
		}
		open = !c.exits(blockOf(cl.Body))
	}
	return c.finishSwitch(x, dom, covered)
}

// mayAssign reports a region that may assign sym.
func (c *checker) mayAssign(sym *symbol, body []Stmt) bool {
	return len(c.survivors(map[*symbol]Type{sym: sym.Type}, blockOf(body))) == 0
}

// domainOf finds what a switch on disc narrows.
func (c *checker) domainOf(disc Expr, st Type) switchDomain {
	if sym, ok := c.plainVar(disc); ok {
		return switchDomain{sym: sym, parts: st.parts()}
	}
	if sym, prop, ok := c.discriminant(disc); ok {
		return switchDomain{sym: sym, prop: prop, parts: c.flowType(sym).parts()}
	}
	return switchDomain{parts: st.parts()}
}

func blockOf(stmts []Stmt) *Block {
	pos := Pos{}
	if len(stmts) > 0 {
		pos = stmts[0].Position()
	}
	return &Block{Pos: pos, Stmts: stmts}
}

// caseTest checks one `case` expression against the scrutinee type st and
// returns its literal when it is a constant, or TypeInvalid.
func (c *checker) caseTest(cl *Case, st Type, covered []Type) (Type, error) {
	t, err := c.expect(cl.Test, st)
	if err != nil {
		return TypeInvalid, err
	}
	if t.IsNullable() || t == TypeNull {
		return TypeInvalid, c.errAt(cl.Test.Position(), "a 'case' cannot be null here: the switch value is never null")
	}
	if widen(t) != widen(st) {
		return TypeInvalid, c.errAt(cl.Test.Position(), "a 'case' of type %s can never match a 'switch' over %s", t, st)
	}
	lit, isConst := c.constOf(cl.Test)
	if !isConst {
		return TypeInvalid, nil
	}
	if finite(st) && !overlaps(lit, st) {
		return TypeInvalid, c.errAt(cl.Test.Position(), "case %s can never match a value of type %s", lit, st)
	}
	if containsValue(covered, lit) {
		return TypeInvalid, c.errAt(cl.Test.Position(), "duplicate case %s", lit)
	}
	c.info.CaseConsts[cl] = lit
	return lit, nil
}

// caseBody checks a clause's statements with the variable narrowed to what
// the literals in group select; tainted leaves it as it is. A default
// clause also gets what no case before it covers.
func (c *checker) caseBody(x *Switch, cl *Case, dom switchDomain, group []Type, tainted bool) error {
	pop := c.pushScope()
	defer pop()
	if dom.sym != nil && !tainted {
		t := dom.narrowed(group)
		if cl.Test == nil {
			parts, missing := dom.remaining(c.coveredBefore(x, cl))
			t = UnionOf(append(parts, t))
			if len(missing) > 0 && len(group) == 0 {
				c.missing[dom.sym] = missingInfo{typ: t, desc: listMissing(missing)}
			}
		}
		c.narrow(map[*symbol]Type{dom.sym: t})
	}
	if err := c.checkStmts(cl.Body); err != nil {
		return err
	}
	c.info.ScopeSyms[cl] = c.scope.order
	return nil
}

// coveredBefore lists the constant cases before clause cl.
func (c *checker) coveredBefore(x *Switch, cl *Case) []Type {
	var out []Type
	for _, k := range x.Cases {
		if k == cl {
			break
		}
		if lit, ok := c.info.CaseConsts[k]; ok {
			out = append(out, lit)
		}
	}
	return out
}

// finishSwitch decides exhaustiveness. After a switch with no default
// whose clauses all leave (none breaks out, and the last one exits), only
// the values no case covers reach the next statement, so the variable is
// narrowed to them.
func (c *checker) finishSwitch(x *Switch, dom switchDomain, covered []Type) error {
	hasDefault := len(x.Cases) > 0 && x.Cases[len(x.Cases)-1].Test == nil
	parts, missing := dom.remaining(covered)
	exhaustive := hasDefault || len(parts) == 0
	c.info.Exhaustive[x] = exhaustive
	if exhaustive {
		return nil
	}
	if len(missing) > 0 {
		c.switchMissing[x] = listMissing(missing)
	}
	if dom.sym == nil || len(x.Cases) == 0 || breaksTo(x) || !c.exits(blockOf(x.Cases[len(x.Cases)-1].Body)) {
		return nil
	}
	t := UnionOf(parts)
	c.narrow(map[*symbol]Type{dom.sym: t})
	if len(missing) > 0 {
		c.missing[dom.sym] = missingInfo{typ: t, desc: c.switchMissing[x]}
	}
	return nil
}

// switchEnds reports a switch none of whose paths falls out of it, f
// telling how the last clause ends (by returning, or by any exit): it is
// exhaustive, nothing breaks out of it, and the last clause ends.
func (c *checker) switchEnds(x *Switch, f func(Stmt) bool) bool {
	if len(x.Cases) == 0 || !c.info.Exhaustive[x] || breaksTo(x) {
		return false
	}
	for i, cl := range x.Cases {
		body := blockOf(cl.Body)
		// A clause either ends as f says, or falls into the next one; one
		// that leaves otherwise (a `continue`) does not count.
		if !f(body) && (c.exits(body) || i == len(x.Cases)-1) {
			return false
		}
	}
	return true
}

// breaksTo reports a `break` that leaves the switch x.
func breaksTo(x *Switch) bool {
	var walk func(n Node) bool
	walk = func(n Node) bool {
		switch n.(type) {
		case *Break:
			return true
		case *While, *For, *ForOf, *Switch, *FuncLit, *FuncStmt:
			return false
		}
		for _, ch := range children(n) {
			if walk(ch) {
				return true
			}
		}
		return false
	}
	for _, cl := range x.Cases {
		for _, s := range cl.Body {
			if walk(s) {
				return true
			}
		}
	}
	return false
}

// notExhaustive explains a missing return caused by a switch that ends the
// function but does not cover every value: the code relies on its
// exhaustiveness, so the missing members are the error.
func (c *checker) notExhaustive(body *Block) error {
	if len(body.Stmts) == 0 {
		return nil
	}
	sw, ok := body.Stmts[len(body.Stmts)-1].(*Switch)
	if !ok || c.info.Exhaustive[sw] || c.switchMissing[sw] == "" || breaksTo(sw) ||
		!c.alwaysReturns(blockOf(sw.Cases[len(sw.Cases)-1].Body)) {
		return nil
	}
	return c.errAt(sw.Pos, "switch is not exhaustive: missing %s", c.switchMissing[sw])
}

// neverMismatch explains a failed `const x: never = v`: when v is a
// variable a switch left with uncovered members, the error lists them.
func (c *checker) neverMismatch(d *VarDecl, got Type) error {
	if sym, ok := c.plainVar(d.Value); ok {
		if mi, ok := c.missing[sym]; ok && mi.typ == c.flowType(sym) {
			return c.errAt(d.Value.Position(), "switch is not exhaustive: missing %s", mi.desc)
		}
	}
	return c.errAt(d.Value.Position(), "cannot assign a value of type %s to %q of type never; %s still has values here",
		got, d.Name, describeExpr(d.Value))
}

// isInt32 reports a number usable as a SWITCH_I32 key.
func isInt32(f float64) bool {
	return f == math.Trunc(f) && f >= math.MinInt32 && f <= math.MaxInt32
}
