package compiler

import (
	"fmt"
	"strings"
)

// match (stage 20): the TC39 pattern-matching form, as an expression.
// Each arm is checked as a chain of steps (a hidden variable to declare, or
// a boolean test) that codegen emits with jumps; bindings are ordinary
// constants of the arm. Narrowing reuses the stage-9c facts, and
// exhaustiveness the same "missing" listing as `switch`.

// MatchPlan is the checked form of a match: the hidden variable holding the
// subject, the steps of each arm, and the type of the whole expression.
type MatchPlan struct {
	Subject *VarDecl
	Arms    [][]armStep
	Result  Type
}

// armStep is one step of an arm: Decl declares a binding or a hidden
// sub-value; Test is a boolean that must hold, or the next arm is tried.
type armStep struct {
	Decl *VarDecl
	Test Expr
}

// tagField is the property that tells the variants of a data enum apart.
const tagField = "$tag"

// armBuilder accumulates the steps of one arm.
type armBuilder struct {
	c       *checker
	steps   []armStep
	msym    *symbol
	failing []Type
	orig    *symbol
	// refutable: some test is not about the subject's own type, so the arm
	// covers nothing for the exhaustiveness check.
	refutable bool
	hasTest   bool
	seq       *int
}

func (c *checker) match(x *Match, want Type) (Type, error) {
	if len(x.Arms) == 0 {
		return TypeInvalid, c.errAt(x.Pos, "a match needs at least one arm")
	}
	pop := c.pushScope()
	defer pop()
	subj := &VarDecl{Pos: x.Subject.Position(), Name: "%m", NamePos: x.Subject.Position(), Value: x.Subject, IsConst: true}
	if err := c.varDecl(subj); err != nil {
		return TypeInvalid, err
	}
	msym, _ := c.scope.lookup("%m")
	if msym.Type == TypeBool {
		msym.Type = UnionOf([]Type{literalType(litInfo{base: TypeBool}), literalType(litInfo{base: TypeBool, b: true})})
	}
	c.info.ScopeSyms[x] = c.scope.order
	plan := &MatchPlan{Subject: subj}
	// A plain variable as the subject is narrowed too, so `when null: ...;
	// default: x + 1` sees a non-null x.
	var orig *symbol
	if sym, ok := c.plainVar(x.Subject); ok && !sym.captured && !sym.assigned {
		orig = sym
	}
	rem := msym.Type
	seq := 0
	var types []Type
	hasDefault := false
	for _, arm := range x.Arms {
		if hasDefault {
			return TypeInvalid, c.errAt(arm.Pos, "'default' must be the last arm of a match")
		}
		if arm.Pat != nil && len(rem.parts()) == 0 {
			return TypeInvalid, c.errAt(arm.Pos, "this arm can never match: every case is already covered")
		}
		steps, next, t, err := c.matchArm(arm, msym, orig, rem, want, &seq)
		if err != nil {
			return TypeInvalid, err
		}
		if arm.Pat == nil {
			hasDefault = true
		}
		plan.Arms = append(plan.Arms, steps)
		rem = next
		types = append(types, t)
	}
	if len(rem.parts()) > 0 {
		return TypeInvalid, c.errAt(x.Pos, "match is not exhaustive: missing %s; add the missing patterns or a 'default' arm",
			c.listUncovered(rem.parts()))
	}
	res, err := c.matchResult(x, types, want)
	if err != nil {
		return TypeInvalid, err
	}
	plan.Result = res
	c.info.Matches[x] = plan
	return res, nil
}

// matchResult is the type of the whole match: the union of the arm types, or
// the expected type when every arm fits it.
func (c *checker) matchResult(x *Match, types []Type, want Type) (Type, error) {
	voids := 0
	for _, t := range types {
		if t == TypeVoid {
			voids++
		}
	}
	switch {
	case voids == len(types):
		return TypeVoid, nil
	case voids > 0:
		for i, t := range types {
			if t == TypeVoid {
				return TypeInvalid, c.errAt(x.Arms[i].Body.Position(), "the arms of a match must all produce a value, or none of them")
			}
		}
	}
	if want != TypeInvalid {
		fits := true
		for _, t := range types {
			fits = fits && assignable(t, want)
		}
		if fits {
			return want, nil
		}
	}
	res := types[0]
	for _, t := range types[1:] {
		if j, ok := join(res, t); ok {
			res = j
		} else {
			res = UnionOf([]Type{res, t})
		}
	}
	return inferred(res), nil
}

// matchArm checks one arm in a scope of its own and returns its steps, what
// the subject may still be after it, and its body's type.
func (c *checker) matchArm(arm *MatchArm, msym, orig *symbol, rem, want Type, seq *int) ([]armStep, Type, Type, error) {
	pop := c.pushScope()
	defer pop()
	c.narrow(map[*symbol]Type{msym: rem})
	b := &armBuilder{c: c, msym: msym, seq: seq}
	if orig != nil {
		c.narrow(map[*symbol]Type{orig: rem})
		b.orig = orig
	}
	if arm.Pat != nil {
		if err := b.pat(arm.Pat, b.subject(), true); err != nil {
			return nil, TypeInvalid, TypeInvalid, err
		}
	}
	if arm.Guard != nil {
		if err := c.condition(arm.Guard, "when"); err != nil {
			return nil, TypeInvalid, TypeInvalid, err
		}
		b.steps = append(b.steps, armStep{Test: arm.Guard})
		c.narrow(c.facts(arm.Guard, true))
	}
	body, err := c.expect(arm.Body, want)
	if err != nil {
		return nil, TypeInvalid, TypeInvalid, err
	}
	c.info.ScopeSyms[arm] = c.scope.order
	next := rem
	if arm.Pat == nil {
		next = TypeNever
	} else if arm.Guard == nil && !b.refutable {
		next = TypeNever
		if b.hasTest {
			next = UnionOf(b.failing)
		}
	}
	return b.steps, next, body, nil
}

// subject is a fresh reference to the matched value.
func (b *armBuilder) subject() *Ident { return &Ident{Name: b.msym.Name} }

func (b *armBuilder) hidden() string {
	*b.seq++
	return fmt.Sprintf("%%p%d", *b.seq)
}

// declare adds a constant step and checks it in the arm's scope.
func (b *armBuilder) declare(name string, at Pos, value Expr) error {
	d := &VarDecl{Pos: at, Name: name, NamePos: at, Value: value, IsConst: true}
	if err := b.c.varDecl(d); err != nil {
		return err
	}
	b.steps = append(b.steps, armStep{Decl: d})
	return nil
}

// test checks a boolean test about the value held by id, records what it
// proves, and narrows the arm to it. top is true for a test about the
// subject itself, which is what exhaustiveness is computed from.
func (b *armBuilder) test(t Expr, top bool) error {
	c := b.c
	if _, err := c.expr(t); err != nil {
		return err
	}
	if top {
		b.hasTest = true
		if f, ok := c.facts(t, false)[b.msym]; ok {
			b.failing = append(b.failing, f.parts()...)
		} else {
			b.failing = append(b.failing, c.flowType(b.msym).parts()...)
		}
	} else {
		b.refutable = true
	}
	b.steps = append(b.steps, armStep{Test: t})
	c.narrow(c.facts(t, true))
	if b.orig != nil && top {
		if n, ok := c.facts(t, true)[b.msym]; ok {
			c.narrow(map[*symbol]Type{b.orig: n})
		}
	}
	return nil
}

// ref is a fresh reference to the variable v names.
func ref(at Pos, name string) *Ident { return &Ident{Pos: at, Name: name} }

// pat compiles pattern p against the value held by the variable id names.
// top says that variable is the match subject.
func (b *armBuilder) pat(p Pattern, id *Ident, top bool) error {
	switch x := p.(type) {
	case *PBind:
		if x.Name == "_" {
			return nil
		}
		return b.declare(x.Name, x.Pos, ref(x.Pos, id.Name))
	case *PLit:
		return b.test(&Binary{Pos: x.Pos, Op: PuncStrictEq, Left: ref(x.Pos, id.Name), Right: x.Value}, top)
	case *PQual:
		return b.qual(x, id, top)
	case *PObject:
		return b.object(x, id, top)
	case *PArray:
		return b.array(x, id, top)
	}
	return b.c.errAt(p.Position(), "internal error: unchecked pattern %T", p)
}

// qual compiles `E.M` and `E.V(p, ...)`.
func (b *armBuilder) qual(x *PQual, id *Ident, top bool) error {
	c := b.c
	e, ok := c.enums[x.Enum]
	if _, isVar := c.scope.lookup(x.Enum); !ok || isVar {
		return c.errAt(x.Pos, "%q is not an enum", x.Enum)
	}
	if e.variants == nil {
		if x.Call {
			return c.errAt(x.Pos, "enum %q has no data; write '%s.%s' without parentheses", x.Enum, x.Enum, x.Member)
		}
		if _, has := e.members[x.Member]; !has {
			return c.errAt(x.Pos, "property '%s' does not exist on enum '%s'", x.Member, x.Enum)
		}
		member := &Member{Pos: x.Pos, Object: ref(x.Pos, x.Enum), Name: x.Member, NamePos: x.Pos}
		return b.test(&Binary{Pos: x.Pos, Op: PuncStrictEq, Left: ref(x.Pos, id.Name), Right: member}, top)
	}
	v, ok := e.variants[x.Member]
	if !ok {
		return c.errAt(x.Pos, "property '%s' does not exist on enum '%s'", x.Member, x.Enum)
	}
	if len(x.Args) != len(v.fields) {
		return c.errAt(x.Pos, "variant '%s.%s' has %d field(s), the pattern has %d", x.Enum, x.Member, len(v.fields), len(x.Args))
	}
	tag := &Member{Pos: x.Pos, Object: ref(x.Pos, id.Name), Name: tagField, NamePos: x.Pos}
	lit := &StringLit{Pos: x.Pos, Value: x.Enum + "." + x.Member}
	if err := b.test(&Binary{Pos: x.Pos, Op: PuncStrictEq, Left: tag, Right: lit}, top); err != nil {
		return err
	}
	for i, sub := range x.Args {
		field := &Member{Pos: sub.Position(), Object: ref(x.Pos, id.Name), Name: v.fields[i], NamePos: sub.Position()}
		if err := b.sub(sub, field, id, top); err != nil {
			return err
		}
	}
	return nil
}

// sub compiles pattern p against the part of the value of id that path
// reads. A literal is tested in place, so the discriminant tests keep
// narrowing the variable; anything else gets a hidden variable.
func (b *armBuilder) sub(p Pattern, path Expr, id *Ident, top bool) error {
	switch x := p.(type) {
	case *PBind:
		if x.Name == "_" {
			return nil
		}
		return b.declare(x.Name, x.Pos, path)
	case *PLit:
		return b.test(&Binary{Pos: x.Pos, Op: PuncStrictEq, Left: path, Right: x.Value}, top)
	}
	h := b.hidden()
	if err := b.declare(h, p.Position(), path); err != nil {
		return err
	}
	return b.pat(p, ref(p.Position(), h), false)
}

// object compiles `{ a, b: pattern }` and the `Class { ... }` form.
func (b *armBuilder) object(x *PObject, id *Ident, top bool) error {
	c := b.c
	if x.Class != "" {
		k, ok := c.classes[x.Class]
		if !ok {
			return c.errAt(x.Pos, "%q is not a class", x.Class)
		}
		test := &Binary{Pos: x.Pos, Op: KwInstanceof, Left: ref(x.Pos, id.Name), Right: ref(x.Pos, k.name)}
		if err := b.test(test, top); err != nil {
			return err
		}
	}
	// Literal properties first: they are the discriminants, and a property
	// of a union can only be read once they have narrowed it.
	var first, rest []PProp
	for _, pr := range x.Props {
		switch pr.Pat.(type) {
		case *PLit, *PQual:
			first = append(first, pr)
		default:
			rest = append(rest, pr)
		}
	}
	for _, pr := range append(first, rest...) {
		pat := pr.Pat
		if pat == nil {
			pat = &PBind{Pos: pr.Pos, Name: pr.Name}
		}
		path := &Member{Pos: pr.Pos, Object: ref(pr.Pos, id.Name), Name: pr.Name, NamePos: pr.Pos}
		if err := b.sub(pat, path, id, top); err != nil {
			return err
		}
	}
	return nil
}

// array compiles `[a, b]`: a tuple of that length, or an array holding
// exactly that many elements.
func (b *armBuilder) array(x *PArray, id *Ident, top bool) error {
	c := b.c
	sym, _ := c.scope.lookup(id.Name)
	t := c.flowType(sym)
	switch {
	case t.IsTuple():
		if n := len(t.TupleElems()); n != len(x.Elems) {
			return c.errAt(x.Pos, "this pattern has %d element(s), but the tuple %s has %d", len(x.Elems), t, n)
		}
	case t.IsArray():
		length := &Member{Pos: x.Pos, Object: ref(x.Pos, id.Name), Name: "length", NamePos: x.Pos}
		count := &NumberLit{Pos: x.Pos, Value: float64(len(x.Elems))}
		if err := b.test(&Binary{Pos: x.Pos, Op: PuncStrictEq, Left: length, Right: count}, false); err != nil {
			return err
		}
	default:
		return c.errAt(x.Pos, "an array pattern needs an array or a tuple, found %s", t)
	}
	for i, el := range x.Elems {
		path := &Index{Pos: el.Position(), Object: ref(x.Pos, id.Name), Index: &NumberLit{Pos: el.Position(), Value: float64(i)}}
		if err := b.sub(el, path, id, top); err != nil {
			return err
		}
	}
	return nil
}

// listUncovered is listMissing, naming a data-enum variant `Enum.Variant`.
func (c *checker) listUncovered(parts []Type) string {
	names := make([]string, len(parts))
	for i, p := range parts {
		names[i] = p.String()
		for _, e := range c.enums {
			for vname, v := range e.variants {
				if v.typ == p {
					names[i] = e.name + "." + vname
				}
			}
		}
	}
	return strings.Join(names, ", ")
}
