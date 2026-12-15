package compiler

// @OnEvent (stage 34c); see spec/types.md section 21. The decorator names an
// event of a typed event map and decorates a method of a class. The checker
// verifies both against the map and rewrites the decorator into a call of
// `onEventBind` in tsv:events with a bridge it generates from the types:
//
//	(self: C): AppEvents["name"] => (a: A, b: B): void => { self.method(a, b) }
//
// The library can then call the method with no dynamic `this`, no cast and no
// runtime check. The method itself is never altered.

const eventsModule = "@std/events.tsv"

// onEventDecs rewrites the @OnEvent decorators in decs, which stand on member
// (nil when they stand on a class or a parameter, where they are an error).
func (c *checker) onEventDecs(k *classInfo, decs []*Decorator, member *ClassMember) error {
	env := c.envs[fileID(eventsModule)]
	for _, dec := range decs {
		call, isCall := dec.Expr.(*Call)
		callee := dec.Expr
		if isCall {
			callee = call.Callee
		}
		if c.stdFuncName(callee, env, eventsModule) != "OnEvent" {
			continue
		}
		switch {
		case member == nil || member.Fn == nil:
			return c.errAt(dec.Pos, "@OnEvent can only decorate a method")
		case member.Static:
			return c.errAt(dec.Pos, "@OnEvent cannot decorate the static method %s: a handler needs an instance", member.Name)
		case member.Accessor != "":
			return c.errAt(dec.Pos, "@OnEvent cannot decorate an accessor")
		case member.Access != "":
			return c.errAt(dec.Pos, "@OnEvent method %s must be public: the library calls it from outside the class", member.Name)
		case !isCall || len(call.TypeArgs) != 1:
			return c.errAt(dec.Pos, "@OnEvent needs the event map it belongs to: @OnEvent<AppEvents>(\"name\")")
		case len(call.Args) == 0 || len(call.Args) > 2:
			return c.errAt(dec.Pos, "@OnEvent takes the event name and optional options: @OnEvent<AppEvents>(\"name\", { once: true })")
		}
		if err := c.rewriteOnEvent(k, dec, call, member, env); err != nil {
			return err
		}
	}
	return nil
}

func (c *checker) rewriteOnEvent(k *classInfo, dec *Decorator, call *Call, member *ClassMember, env *modEnv) error {
	name, ok := call.Args[0].(*StringLit)
	if !ok {
		return c.errAt(call.Args[0].Position(), "the event name of @OnEvent must be a string literal, so it can be checked against the event map")
	}
	events, err := c.resolve(call.TypeArgs[0])
	if err != nil {
		return err
	}
	if !namedInterface(events) {
		return c.errAt(call.TypeArgs[0].Pos, "the event map of @OnEvent must be an interface, found %s", events)
	}
	obj, err := c.objectOf(events, "@OnEvent", call.TypeArgs[0].Pos)
	if err != nil {
		return err
	}
	ev, ok := obj.obj().member(name.Value)
	if !ok {
		return c.errAt(call.Args[0].Position(), "%q is not an event of %s", name.Value, events)
	}
	listener := ev.Type
	if !listener.IsFunc() || listener.IsNullable() {
		return c.errAt(call.Args[0].Position(), "event %q of %s is not a listener type, found %s", name.Value, events, listener)
	}
	m := k.method(member.Name)
	if m == nil {
		return nil
	}
	lp := listener.Params()
	for i, mp := range m.typ.Params() {
		if i >= len(lp) {
			return c.errAt(dec.Pos, "method %s takes %d parameter(s) but event %q of %s gives only %d: %s", member.Name, len(m.typ.Params()), name.Value, events, len(lp), listener)
		}
		if !assignable(lp[i], mp) {
			return c.errAt(dec.Pos, "parameter %d of method %s is %s, but event %q of %s gives a %s", i+1, member.Name, mp, name.Value, events, lp[i])
		}
	}
	c.bindEntity("$onEventBind", env, "onEventBind")
	pos := call.Pos
	known := func(t Type) *TypeNode { return &TypeNode{Pos: pos, Known: t} }
	var params []Param
	var args []Expr
	for i, t := range lp {
		n := "%a" + string(rune('a'+i))
		params = append(params, Param{Pos: pos, Name: n, Type: known(t)})
		if i < len(m.typ.Params()) {
			args = append(args, &Ident{Pos: pos, Name: n})
		}
	}
	invoke := &Call{Pos: pos, Callee: &Member{Pos: pos, Object: &Ident{Pos: pos, Name: "%self"}, Name: member.Name, NamePos: pos}, Args: args}
	inner := &FuncLit{Pos: pos, Fn: &FuncDecl{Pos: pos, Name: anonymous, NamePos: pos, Arrow: true, Params: params,
		Result: known(TypeVoid), Body: &Block{Pos: pos, Stmts: []Stmt{&ExprStmt{Pos: pos, Expr: invoke}}}}}
	bridge := &FuncLit{Pos: pos, Fn: &FuncDecl{Pos: pos, Name: anonymous, NamePos: pos, Arrow: true,
		Params:   []Param{{Pos: pos, Name: "%self", Type: known(k.typ)}},
		Result:   known(listener),
		ExprBody: inner}}
	var opts Expr = &NullLit{Pos: pos}
	if len(call.Args) == 2 {
		opts = call.Args[1]
	}
	key := literalType(litInfo{base: TypeString, str: name.Value})
	dec.Expr = &Call{Pos: call.Pos, Callee: &Ident{Pos: pos, Name: "$onEventBind"},
		TypeArgs: []*TypeNode{known(events), known(key), known(k.typ)},
		Args:     []Expr{call.Args[0], opts, bridge}}
	for _, e := range k.eventMaps {
		if e == events {
			return nil
		}
	}
	k.eventMaps = append(k.eventMaps, events)
	return nil
}
