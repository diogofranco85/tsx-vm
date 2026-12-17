package compiler

// Records at check time (stage 46, spec/types.md section 25): the value
// equality helpers and `copy`. See parser_record.go for the class a record
// is.

// thisDefault is the default `= $this` of a record's copy parameters: the
// call takes the same field of the receiver.
const thisDefault = "$this"

func isThisDefault(p Param) bool {
	id, ok := p.Default.(*Ident)
	return ok && id.Name == thisDefault
}

// isRecord reports a record type, nullable or not.
func isRecord(t Type) bool {
	nn := t.NonNull()
	return nn.IsClass() && nn.obj().class.decl.Record
}

// eqHelpers are the calls the compiler lowers by the type argument:
// `$rsame<T>(a, b)` and `$rhash<T>(a)` for the fields of a record (arrays and
// nested records by value), `$keyEq<K>` and `$keyHash<K>` for the keys of Map
// and Set (a record by value, anything else as SameValueZero by identity).
var eqHelpers = map[string]int{"$rsame": 2, "$rhash": 1, "$keyEq": 2, "$keyHash": 1}

// eqCall lowers `$rsame<T>(a, b)` and its relatives once T is known, so a Map
// whose keys are not records compiles to the plain native calls, as before.
func (c *checker) eqCall(call *Call, callee *Ident) (Type, bool, error) {
	n, ok := eqHelpers[callee.Name]
	if !ok || len(call.TypeArgs) != 1 || len(call.Args) != n {
		return TypeInvalid, false, nil
	}
	if _, user := c.funcs[callee.Name]; user {
		return TypeInvalid, false, nil
	}
	t, err := c.resolve(call.TypeArgs[0])
	if err != nil {
		return TypeInvalid, true, err
	}
	eq := n == 2
	deep := callee.Name[1] == 'r'
	at := call.Pos
	fn := func(name string) Expr { return &Ident{Pos: at, Name: name} }
	method := func(name string) Expr { return &Member{Pos: at, Object: call.Args[0], Name: name, NamePos: at} }
	generic := func(name string, arg Type) Expr {
		return &Call{Pos: at, Callee: fn(name), TypeArgs: []*TypeNode{{Pos: at, Known: arg}}, Args: call.Args}
	}
	pick := func(h, s string) string {
		if eq {
			return s
		}
		return h
	}
	var lowered Expr
	switch {
	case isRecord(t) && !t.IsNullable():
		if eq {
			lowered = &Call{Pos: at, Callee: method("equals"), Args: call.Args[1:]}
		} else {
			lowered = &Call{Pos: at, Callee: method("hashCode")}
		}
	case t.IsNullable() && (isRecord(t) || deep && t.NonNull().IsArray()):
		lowered = generic(pick("recHashOpt", "recEqOpt"), t.NonNull())
	case deep && t.IsArray():
		lowered = generic(pick("recArrHash", "recArrEq"), t.Elem())
	case !deep:
		// A key that is not a record: the host's SameValueZero, with no call
		// in between.
		lowered = &Call{Pos: at, Callee: fn(pick("recHashCode", "recHashSame")), Args: call.Args}
	case eq && (t == TypeString || t == TypeBool || t == TypeBigInt):
		lowered = &Binary{Pos: at, Op: PuncStrictEq, Left: call.Args[0], Right: call.Args[1]}
	case eq:
		lowered = generic("recSame", t)
	default:
		lowered = generic("recHash", t)
	}
	rt, err := c.expr(lowered)
	if err != nil {
		return TypeInvalid, true, err
	}
	c.info.Desugar[call] = lowered
	return rt, true, nil
}

// fillThis gives `p.copy(...)` the fields it omits: the same field of the
// receiver. The receiver is evaluated once per field, so it must be a name or
// a chain of fields. done is false when the call has no such parameter.
func (c *checker) fillThis(call *Call, m *Member, params []Param) (Type, bool, error) {
	for i, p := range params {
		if i >= len(call.Args) {
			break
		}
		id, ok := call.Args[i].(*Ident)
		if !isThisDefault(p) || !ok || id.Name != thisDefault {
			continue
		}
		if !pureReceiver(m.Object) {
			return TypeInvalid, true, c.errAt(m.Object.Position(),
				"the receiver of %s is read once per omitted field: put it in a variable first", strQuote(m.Name))
		}
		call.Args[i] = &Member{Pos: call.Pos, Object: m.Object, Name: p.Name, NamePos: call.Pos}
	}
	return TypeInvalid, false, nil
}

func pureReceiver(e Expr) bool {
	switch x := e.(type) {
	case *Ident, *ThisExpr:
		return true
	case *Member:
		return pureReceiver(x.Object)
	}
	return false
}

// copyCall rewrites `expr.copy(args)` on a record, when expr is not a name or
// a chain of fields, to `do { const r = expr; r.copy(args) }`, so fillThis can
// read the omitted fields from a receiver evaluated once. done is false when
// the call is something else.
func (c *checker) copyCall(call *Call, m *Member) (Type, bool, error) {
	if m.Name != "copy" || call.Optional || pureReceiver(m.Object) {
		return TypeInvalid, false, nil
	}
	rt, err := c.expr(m.Object)
	if err != nil || !isRecord(rt) || rt.IsNullable() {
		return TypeInvalid, false, nil
	}
	at := call.Pos
	recv := &Ident{Pos: m.Object.Position(), Name: "%copy"}
	decl := &VarDecl{Pos: at, Name: recv.Name, NamePos: at, Value: m.Object, IsConst: true}
	inner := *call
	inner.Callee = &Member{Pos: m.Pos, Object: recv, Name: m.Name, NamePos: m.NamePos}
	call.Names, call.NamePos = nil, nil
	be := &BlockExpr{Pos: at, Block: &Block{Pos: at, Stmts: []Stmt{decl}}, Value: &inner}
	t, err := c.blockExpr(be, TypeInvalid)
	if err != nil {
		return TypeInvalid, true, err
	}
	c.info.Desugar[call] = be
	return t, true, nil
}
