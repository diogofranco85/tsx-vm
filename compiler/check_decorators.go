package compiler

import (
	"sort"
	"strconv"

	"github.com/diogofranco85/tsx-vm/vm"
)

// Decorators (stage 18): validation and ordering. A decorator is an ordinary
// function taking the context of its target and returning void, run once
// where its class is declared. See spec/types.md, "Decorators".

const decoratorsModule = "@std/decorators.tsv"

// decoratorEnv is the environment of the `decorators` module, which the
// loader adds to every program that uses `@` or names one of its types.
func (c *checker) decoratorEnv() *modEnv { return c.envs[fileID(decoratorsModule)] }

// ctxNames and runNames are the context class and the runner function, in
// the decorators module, of each target.
var (
	ctxNames = [...]string{"ClassDecorator", "MethodDecorator", "FieldDecorator", "ParameterDecorator"}
	runNames = [...]string{"runClass", "runMethod", "runField", "runParam"}
)

// decoratorGroup is the runs of one member (or of the constructor) in source
// order of the member.
type decoratorGroup struct {
	pos    Pos
	static bool
	runs   []*DecoratorRun
}

// decoratorRuns validates the decorators of k and returns them in the order
// they run: members and parameters first, static ones before instance ones,
// each in source order, then the class's own; the several decorators of one
// target run bottom-up, the closest to it first.
func (c *checker) decoratorRuns(k *classInfo) ([]*DecoratorRun, error) {
	d := k.decl
	var groups []decoratorGroup
	add := func(pos Pos, static bool, name string, member *ClassMember, fn *FuncDecl) error {
		g := decoratorGroup{pos: pos, static: static}
		if member != nil {
			if err := c.onEventDecs(k, member.Decorators, member); err != nil {
				return err
			}
			target := vm.SiteField
			if member.Fn != nil {
				target = vm.SiteMethod
			}
			runs, err := c.checkTarget(member.Decorators, target, &DecoratorRun{Name: member.Name, Static: static})
			if err != nil {
				return err
			}
			g.runs = append(g.runs, runs...)
		}
		if fn != nil {
			offset := 0
			if len(fn.Params) > 0 && fn.Params[0].Name == "this" && fn.Params[0].Type == nil {
				offset = 1
			}
			for i, p := range fn.Params[offset:] {
				if err := c.onEventDecs(k, p.Decorators, nil); err != nil {
					return err
				}
				target, proto := vm.SiteParam, &DecoratorRun{Name: p.Name, Member: name, Index: i, Static: static}
				if p.RecordField {
					// A record component is a field of the record.
					target, proto = vm.SiteField, &DecoratorRun{Name: p.Name}
				}
				runs, err := c.checkTarget(p.Decorators, target, proto)
				if err != nil {
					return err
				}
				g.runs = append(g.runs, runs...)
			}
		}
		groups = append(groups, g)
		return nil
	}
	if d.Ctor != nil {
		if err := add(d.Ctor.Pos, false, "constructor", nil, d.Ctor); err != nil {
			return nil, err
		}
	}
	for _, m := range d.Members {
		if err := add(m.Pos, m.Static, m.Name, m, m.Fn); err != nil {
			return nil, err
		}
	}
	sort.SliceStable(groups, func(i, j int) bool {
		a, b := groups[i], groups[j]
		if a.static != b.static {
			return a.static
		}
		return a.pos.Line < b.pos.Line || (a.pos.Line == b.pos.Line && a.pos.Col < b.pos.Col)
	})
	var out []*DecoratorRun
	for _, g := range groups {
		out = append(out, g.runs...)
	}
	if err := c.onEventDecs(k, d.Decorators, nil); err != nil {
		return nil, err
	}
	runs, err := c.checkTarget(d.Decorators, vm.SiteClass, &DecoratorRun{Name: d.Name})
	if err != nil {
		return nil, err
	}
	out = append(out, runs...)
	for _, r := range out {
		if r.Site == "" {
			r.Site = siteText(k.name, r, c.file)
		}
	}
	return out, nil
}

// siteText names a decorator site for the error of a decorator that throws.
func siteText(class string, r *DecoratorRun, file string) string {
	where := class
	switch r.Target {
	case vm.SiteMethod, vm.SiteField:
		where = class + "." + r.Name
	case vm.SiteParam:
		where = class + "." + r.Member + " parameter " + r.Name
	}
	return "@" + r.Dec.Text + " on " + where + " (" + file + ":" + strconv.Itoa(r.Dec.Pos.Line) + ":" + strconv.Itoa(r.Dec.Pos.Col) + ")"
}

// checkTarget validates each decorator of one target against that target's
// context type and returns its runs, bottom-up. proto carries the fields
// every run of the target shares.
func (c *checker) checkTarget(decs []*Decorator, target vm.SiteTarget, proto *DecoratorRun) ([]*DecoratorRun, error) {
	if len(decs) == 0 {
		return nil, nil
	}
	env := c.decoratorEnv()
	ctx := env.named[ctxNames[target]]
	run := env.funcs[runNames[target]]
	var out []*DecoratorRun
	for i := len(decs) - 1; i >= 0; i-- {
		dec := decs[i]
		if err := c.checkDecorator(dec, ctx, target); err != nil {
			return nil, err
		}
		r := *proto
		r.Dec, r.Target, r.Func = dec, target, c.info.FuncOf[run]
		out = append(out, &r)
	}
	return out, nil
}

var targetNames = [...]string{"a class", "a method", "a field", "a parameter"}

// checkDecorator checks that dec is a function taking ctx and returning void.
func (c *checker) checkDecorator(dec *Decorator, ctx Type, target vm.SiteTarget) error {
	root := dec.Expr
	for {
		switch x := root.(type) {
		case *Call:
			root = x.Callee
			continue
		case *Member:
			root = x.Object
			continue
		}
		break
	}
	if id, ok := root.(*Ident); ok && !c.knownName(id.Name) {
		return c.errAt(dec.Pos, "unknown decorator @%s", id.Name)
	}
	t, err := c.expr(dec.Expr)
	if err != nil {
		return err
	}
	if !t.IsFunc() || len(t.Params()) != 1 || !c.assignableTo(ctx, t.Params()[0]) {
		return c.errAt(dec.Pos, "@%s cannot decorate %s: it has type %s, expected a function taking %s (a decorator factory must be called, e.g. @%s(...))",
			dec.Text, targetNames[target], t, ctx, dec.Text)
	}
	if t.Result() != TypeVoid {
		return c.errAt(dec.Pos, "a decorator must return void: @%s returns %s", dec.Text, t.Result())
	}
	return nil
}

// knownName reports whether name is a variable, a function or an import
// namespace in scope.
func (c *checker) knownName(name string) bool {
	if _, ok := c.scope.lookup(name); ok {
		return true
	}
	if _, ok := c.funcs[name]; ok {
		return true
	}
	if _, ok := c.gfuncs[name]; ok {
		return true
	}
	_, ok := c.env.namespaces[name]
	return ok
}

// classArg rewrites `metadataOf(C)`, where C names a class, so the argument
// is a ClassRef: a class is not a value, but its handle is.
func (c *checker) classArg(call *Call, fn *FuncDecl) error {
	if fn.Name != "metadataOf" || fn.Pos.File != fileID(decoratorsModule) || len(call.Args) != 1 {
		return nil
	}
	id, ok := call.Args[0].(*Ident)
	if !ok {
		return nil
	}
	if _, isVar := c.scope.lookup(id.Name); isVar {
		return nil
	}
	if _, generic := c.gclasses[id.Name]; generic {
		return c.errAt(id.Pos, "metadataOf cannot take the generic class %q; decorate and read a non-generic subclass instead", id.Name)
	}
	k, ok := c.classes[id.Name]
	if !ok {
		return nil
	}
	env := c.decoratorEnv()
	call.Args[0] = &ClassRef{Pos: id.Pos, Name: id.Name, Class: k, Handle: c.info.FuncOf[env.funcs["handleOf"]], Type: env.named["ClassHandle"]}
	return nil
}

// classMeta is what the checker hands codegen for the metadata table.
type classMeta struct {
	ctor     []ctorType
	fields   []*fieldInfo // the public instance fields the class declares itself
	runs     []*DecoratorRun
	provider *diProvider
}

type ctorType struct {
	name string
	typ  Type
}

// decorate validates the decorators of the class at s, records the order they
// run in, and collects its constructor parameter types.
func (c *checker) decorate(s *ClassStmt, k *classInfo) error {
	if c.env.mod.Std {
		return nil
	}
	runs, err := c.decoratorRuns(k)
	if err != nil {
		return err
	}
	s.Runs = runs
	meta := &classMeta{runs: runs}
	for i, p := range k.ctor.Params[1:] {
		meta.ctor = append(meta.ctor, ctorType{p.Name, k.ctorSig.Params[i+1]})
	}
	for _, f := range k.fields {
		if f.owner == k && f.access == "" {
			meta.fields = append(meta.fields, f)
		}
	}
	if len(meta.ctor) > 0 || len(runs) > 0 || len(meta.fields) > 0 {
		c.info.Metas[k] = meta
	}
	return nil
}
