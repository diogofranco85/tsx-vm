package compiler

import (
	"github.com/diogofranco85/tsx-vm/vm"
)

// runDecorator emits one decorator application: the decorator's function
// value, then the arguments its runner in the `decorators` module takes (the
// class id, the names, the flags and the site text), then the call. The
// runner builds the context and wraps a throw with the site.
func (g *gen) runDecorator(k *classInfo, r *DecoratorRun) error {
	g.mark(r.Dec.Pos)
	if err := g.expr(r.Dec.Expr); err != nil {
		return err
	}
	argc := 1
	number := func(v float64) error {
		idx, err := g.constNumber(v)
		if err != nil {
			return err
		}
		g.emitU32(vm.OpPushConst, idx)
		g.push(1)
		argc++
		return nil
	}
	text := func(v string) error {
		idx, err := g.constString(v)
		if err != nil {
			return err
		}
		g.emitU32(vm.OpPushConst, idx)
		g.push(1)
		argc++
		return nil
	}
	flag := func(v bool) {
		if v {
			g.emit(vm.OpPushTrue)
		} else {
			g.emit(vm.OpPushFalse)
		}
		g.push(1)
		argc++
	}
	if err := number(g.classID(k.typ)); err != nil {
		return err
	}
	if err := text(r.Name); err != nil {
		return err
	}
	switch r.Target {
	case vm.SiteMethod, vm.SiteField:
		flag(r.Static)
	case vm.SiteParam:
		if err := text(r.Member); err != nil {
			return err
		}
		if err := number(float64(r.Index)); err != nil {
			return err
		}
		flag(r.Static)
	}
	if err := text(r.Site); err != nil {
		return err
	}
	g.emitCall(vm.OpCall, r.Func, argc)
	g.pop(argc)
	return nil
}

// metadata fills the program's class table: each class's constructor
// parameter types and decorator sites.
func (g *gen) metadata() {
	for _, k := range g.info.Classes {
		meta, ok := g.info.Metas[k]
		if !ok {
			continue
		}
		cm := vm.ClassMeta{Type: uint32(g.typeIndex(k.typ))}
		for _, p := range meta.ctor {
			cm.Ctor = append(cm.Ctor, vm.CtorParam{Name: p.name, Type: g.typeRef(p.typ)})
		}
		for _, f := range meta.fields {
			t := g.typeRef(f.typ)
			t.Nullable = t.Nullable || f.optional
			cm.Fields = append(cm.Fields, vm.FieldMeta{Name: f.name, Readonly: f.readonly, Type: t})
		}
		for _, r := range meta.runs {
			s := vm.DecoratorSite{Target: r.Target, Static: r.Static, Name: r.Dec.Text,
				File: g.fileIndex(r.Dec.Pos.File), Line: uint32(r.Dec.Pos.Line), Col: uint32(r.Dec.Pos.Col)}
			switch r.Target {
			case vm.SiteMethod, vm.SiteField:
				s.Member = r.Name
			case vm.SiteParam:
				s.Member, s.Param = r.Member, uint16(r.Index)
			}
			cm.Sites = append(cm.Sites, s)
		}
		if meta.provider != nil {
			cm.Provider = g.provider(meta.provider)
		}
		g.prog.Classes = append(g.prog.Classes, cm)
	}
}

// refNode is a TypeRefInfo before the type table indexes are known: Class is
// the class or named interface the node stands for, or TypeInvalid.
type refNode struct {
	Name     string
	Kind     vm.TypeRefKind
	Nullable bool
	Class    Type
	Args     []refNode
}

// typeRef describes a static type for the runtime.
func (g *gen) typeRef(t Type) vm.TypeRefInfo { return g.refInfo(describeRef(g.info.Insts, t)) }

func (g *gen) refInfo(n refNode) vm.TypeRefInfo {
	out := vm.TypeRefInfo{Name: n.Name, Kind: n.Kind, Nullable: n.Nullable}
	if n.Class != TypeInvalid {
		out.Class = uint32(g.typeIndex(n.Class))
	}
	for _, a := range n.Args {
		out.Args = append(out.Args, g.refInfo(a))
	}
	return out
}

// describeRef describes a static type: a generic instance by its generic's
// name and arguments, a union by its members, a function by its parameters
// then its result. It serves the class table and typeRefOf<T>().
func describeRef(insts map[Type]instRec, t Type) refNode {
	out := refNode{Nullable: t.IsNullable(), Class: TypeInvalid}
	b := t.NonNull()
	args := func(ts ...Type) {
		for _, a := range ts {
			out.Args = append(out.Args, describeRef(insts, a))
		}
	}
	switch {
	case b == TypeNull:
		out.Name, out.Kind = "null", vm.RefNull
	case b.IsClass() || b.IsObject():
		out.Name = b.String()
		if rec, ok := insts[b]; ok {
			out.Name = rec.generic
			args(rec.args...)
		}
		switch {
		case b.IsClass():
			out.Kind, out.Class = vm.RefClass, b
		default:
			out.Kind = vm.RefInterface
			if b.obj().name != "" {
				out.Class = b
			}
		}
	case b.IsPromise():
		out.Name, out.Kind = "Promise", vm.RefClass
		args(b.Elem())
	case b.IsArray():
		out.Name, out.Kind = "Array", vm.RefArray
		args(b.Elem())
	case b.IsTuple():
		out.Name, out.Kind = "Tuple", vm.RefArray
		args(b.TupleElems()...)
	case b.IsFunc():
		out.Name, out.Kind = "Function", vm.RefFunction
		args(append(append([]Type{}, b.Params()...), b.Result())...)
	case b.IsUnion():
		out.Name, out.Kind = "union", vm.RefUnion
		args(b.Members()...)
	default:
		out.Name, out.Kind = b.String(), vm.RefPrimitive
	}
	return out
}

// provider is the providers-table entry of an injectable class.
func (g *gen) provider(p *diProvider) *vm.ProviderInfo {
	out := &vm.ProviderInfo{Lifecycle: p.life, Scope: p.scope, Name: p.name, Tags: p.tags, Eager: p.eager}
	for _, t := range p.provides {
		out.Provides = append(out.Provides, uint32(g.typeIndex(t)))
	}
	for _, d := range p.deps {
		dep := vm.Dep{Kind: d.kind, Name: d.name, Optional: d.optional}
		if d.kind != vm.DepName {
			dep.Type = uint32(g.typeIndex(d.typ))
		}
		out.Deps = append(out.Deps, dep)
	}
	return out
}
