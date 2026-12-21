package compiler

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Checks that give the standard library's Map, Set and JSON their JS shape
// (stage 13): `for...of` and `forEach` over collections, and the JSON calls,
// whose JSON.parse<T> compiles the static T into a validator descriptor.

// stdCollection names "Map", "Set", "URLSearchParams" or "Headers" when t is an instance of the library's
// class of that name, and "" for anything else, a user's own `class Map`
// included.
func (c *checker) stdCollection(t Type) string {
	if !t.IsClass() || t.IsNullable() {
		return ""
	}
	k := t.obj().class
	if !isStdFile(fileName(k.decl.Pos.File)) {
		return ""
	}
	if rec, ok := c.instOf[t]; ok && (rec.generic == "Map" || rec.generic == "Set") {
		return rec.generic
	}
	if k.name == "URLSearchParams" || k.name == "Headers" {
		return k.name
	}
	return ""
}

// isBytes reports the library's Uint8Array or a class that extends it (Buffer
// included): the types `u[i]` reads and writes as bytes.
func isBytes(t Type) bool {
	if !t.IsClass() || t.IsNullable() {
		return false
	}
	for k := t.obj().class; k != nil; k = k.base {
		if k.name == "Uint8Array" && isStdFile(fileName(k.decl.Pos.File)) {
			return true
		}
	}
	return false
}

// collectionForEach checks `map.forEach((value, key) => ...)` and
// `set.forEach(value => ...)`. The callback takes a prefix of (value, key); a
// third `map` argument is not passed.
func (c *checker) collectionForEach(call *Call, m *Member, t Type, coll string) (Type, error) {
	if len(call.Args) != 1 {
		return TypeInvalid, c.errAt(call.Pos, "%q expects 1 argument(s), found %d", "forEach", len(call.Args))
	}
	args := c.instOf[t].args
	params := []Type{args[0], args[0]}
	if coll == "Map" {
		params = []Type{args[1], args[0]}
	}
	fnType, err := c.callback(call.Args[0], "forEach", params, TypeVoid)
	if err != nil {
		return TypeInvalid, err
	}
	owner, gm := t.obj().class.genericMethod("forEach", false)
	idx, _, err := c.instMethod(owner, gm, []Type{fnType}, call.Pos)
	if err != nil {
		return TypeInvalid, err
	}
	c.info.Access[call] = &Access{Kind: AccDirect, Type: t, Func: idx}
	c.invalidateCalls()
	return TypeVoid, nil
}

// jsonCall checks JSON.parse and JSON.stringify.
func (c *checker) jsonCall(call *Call, m *Member) (Type, error) {
	switch m.Name {
	case "parse":
		if len(call.Args) != 1 {
			return TypeInvalid, c.errAt(call.Pos, "%q expects 1 argument(s), found %d", "JSON.parse", len(call.Args))
		}
		if err := c.argument(call.Args[0], TypeString, 0, "JSON.parse"); err != nil {
			return TypeInvalid, err
		}
		if len(call.TypeArgs) == 0 {
			t, err := c.resolve(&TypeNode{Pos: call.Pos, Name: "JsonValue"})
			if err != nil {
				return TypeInvalid, err
			}
			c.lower(call, &Lowering{Operands: call.Args, Native: "Json.any"})
			return t, nil
		}
		if len(call.TypeArgs) != 1 {
			return TypeInvalid, c.errAt(call.Pos, "'JSON.parse' expects 1 type argument, found %d", len(call.TypeArgs))
		}
		t, err := c.resolve(call.TypeArgs[0])
		if err != nil {
			return TypeInvalid, err
		}
		if _, err := schemaOf(t, func(Type) int { return 0 }, map[Type]bool{}); err != nil {
			return TypeInvalid, c.errAt(call.TypeArgs[0].Pos, "JSON.parse<%s>: %v", t, err)
		}
		c.lower(call, &Lowering{Operands: call.Args, Native: "Json.parse", Schema: t})
		return t, nil
	case "stringify":
		if len(call.Args) < 1 || len(call.Args) > 3 {
			return TypeInvalid, c.errAt(call.Pos, "%q expects 1 to 3 argument(s), found %d", "JSON.stringify", len(call.Args))
		}
		vt, err := c.expr(call.Args[0])
		if err != nil {
			return TypeInvalid, err
		}
		if vt == TypeVoid {
			return TypeInvalid, c.errAt(call.Args[0].Position(), "argument 1 of 'JSON.stringify' is void")
		}
		ops := []Expr{call.Args[0], &NullLit{Pos: call.Pos}}
		if len(call.Args) >= 2 {
			if _, ok := call.Args[1].(*NullLit); !ok {
				return TypeInvalid, c.errAt(call.Args[1].Position(), "a replacer is not supported; pass null, then the indent")
			}
		}
		if len(call.Args) == 3 {
			if err := c.argument(call.Args[2], UnionOf([]Type{TypeNumber, TypeString, TypeNull}), 2, "JSON.stringify"); err != nil {
				return TypeInvalid, err
			}
			ops[1] = call.Args[2]
		}
		c.lower(call, &Lowering{Operands: ops, Native: "Json.stringify"})
		return TypeString, nil
	}
	return TypeInvalid, c.noProperty(m, "JSON")
}

// schema is the descriptor JSON.parse<T> hands the VM; see vm/json.go.
type schema struct {
	K string        `json:"k"`
	E []*schema     `json:"e,omitempty"`
	F []schemaField `json:"f,omitempty"`
	T int           `json:"t,omitempty"`
	L any           `json:"l,omitempty"`
	M int           `json:"m,omitempty"` // vm.SchemaMark, unit mode only
	W bool          `json:"w,omitempty"` // partial: private fields left out, toJson only
}

type schemaField struct {
	N string  `json:"n"`
	O bool    `json:"o,omitempty"`
	S *schema `json:"s"`
}

// schemaOf describes t for the validator. shape maps an object type to its
// type table index (codegen), or 0 when only the check is wanted.
func schemaOf(t Type, shape func(Type) int, active map[Type]bool) (*schema, error) {
	return schemaOfMode(t, shape, active, false)
}

// schemaOfMode is schemaOf; db describes a database row (stdlib/modules/
// tdbc_core.tsv): a flat object of number, bigint, string, boolean, Uint8Array,
// literals, null and unions of them.
func schemaOfMode(t Type, shape func(Type) int, active map[Type]bool, db bool) (*schema, error) {
	return schemaBuild(t, shape, active, db, false)
}

// schemaBuild is schemaOfMode; write describes what toJson writes: the public
// fields only, so a class with private fields has a partial schema (W) that
// can write a value but never build one.
func schemaBuild(t Type, shape func(Type) int, active map[Type]bool, db, write bool) (*schema, error) {
	switch nn := t.NonNull(); {
	case t == TypeNull:
		return &schema{K: "z"}, nil
	case t.IsNullable():
		inner, err := schemaBuild(nn, shape, active, db, write)
		if err != nil {
			return nil, err
		}
		return &schema{K: "u", E: []*schema{inner, {K: "z"}}}, nil
	case t == TypeNumber:
		return &schema{K: "n"}, nil
	case t == TypeString:
		return &schema{K: "s"}, nil
	case db && t == TypeBigInt:
		return &schema{K: "g"}, nil
	case db && t.IsClass() && t.obj().class.name == "Date" && isStdFile(fileName(t.obj().class.decl.Pos.File)):
		return &schema{K: "d"}, nil
	case db && isBytes(t):
		if k := t.obj().class; k.name != "Uint8Array" || !isStdFile(fileName(k.decl.Pos.File)) {
			return nil, fmt.Errorf("a column can only be Uint8Array, not %s (a subclass would accept a plain Uint8Array); read it as Uint8Array and wrap it, e.g. Buffer.from(row.data)", t)
		}
		return &schema{K: "y"}, nil
	case t == TypeBool:
		return &schema{K: "b"}, nil
	case t.IsLiteral():
		l := t.lit()
		switch {
		case l.base == TypeNumber:
			return &schema{K: "l", L: l.num}, nil
		case l.base == TypeString:
			return &schema{K: "l", L: l.str}, nil
		}
		return &schema{K: "l", L: l.b}, nil
	case t.IsUnion():
		out := &schema{K: "u"}
		for _, m := range t.Members() {
			e, err := schemaBuild(m, shape, active, db, write)
			if err != nil {
				return nil, err
			}
			out.E = append(out.E, e)
		}
		return out, nil
	case db && (t.IsArray() || t.IsTuple()):
		return nil, fmt.Errorf("a column cannot be an array or a tuple")
	case t.IsArray():
		e, err := schemaBuild(t.Elem(), shape, active, db, write)
		if err != nil {
			return nil, err
		}
		return &schema{K: "a", E: []*schema{e}}, nil
	case t.IsTuple():
		out := &schema{K: "t"}
		for _, el := range t.TupleElems() {
			e, err := schemaBuild(el, shape, active, db, write)
			if err != nil {
				return nil, err
			}
			out.E = append(out.E, e)
		}
		return out, nil
	case t.IsClass():
		// A record is built field by field: its constructor does nothing else.
		// Any other class is built the same way, without running its
		// constructor, so every instance field must be public and describable.
		k := t.obj().class
		if db && len(active) > 0 {
			return nil, fmt.Errorf("a column cannot be a record or a class")
		}
		if isStdFile(fileName(k.decl.Pos.File)) && !k.decl.Record {
			return nil, fmt.Errorf("a class cannot be built from JSON; parse into an interface, a record or a type with the same fields and construct the class from it")
		}
		if k.decl.Abstract {
			return nil, fmt.Errorf("the abstract class %s cannot be built from JSON", k.name)
		}
		if active[t] {
			return nil, fmt.Errorf("recursive types are not supported")
		}
		active[t] = true
		defer delete(active, t)
		out := &schema{K: "o", T: shape(t)}
		for _, f := range k.fields {
			if f.access != "" && write {
				out.W = true
				continue
			}
			if f.access != "" {
				return nil, fmt.Errorf("%s.%s is %s: a class is built from JSON without its constructor, so every instance field must be public (use a record, or parse into an interface and construct the class from it)", f.owner.name, f.name, f.access)
			}
			s, err := schemaBuild(f.typ, shape, active, db, write)
			if err != nil {
				return nil, fmt.Errorf("%s: %v", f.name, err)
			}
			// A missing key of a nullable or optional field reads as null.
			out.F = append(out.F, schemaField{N: f.name, O: f.optional || f.typ.IsNullable(), S: s})
		}
		return out, nil
	case t.IsObject():
		if db && len(active) > 0 {
			return nil, fmt.Errorf("a column cannot be an object")
		}
		if active[t] {
			return nil, fmt.Errorf("recursive types are not supported")
		}
		active[t] = true
		defer delete(active, t)
		out := &schema{K: "o"}
		for _, mem := range t.obj().members {
			if mem.Method {
				return nil, fmt.Errorf("the method %q cannot be read from JSON", mem.Name)
			}
			f, err := schemaBuild(mem.Type, shape, active, db, write)
			if err != nil {
				return nil, fmt.Errorf("%s: %v", mem.Name, err)
			}
			out.F = append(out.F, schemaField{N: mem.Name, O: mem.Optional, S: f})
		}
		out.T = shape(ObjectOf(t.obj().members))
		return out, nil
	}
	return nil, fmt.Errorf("the type %s cannot be read from JSON", t)
}

// schemaText is the descriptor of t as the VM reads it.
func (g *gen) schemaText(t Type, db, write bool) (string, error) {
	s, err := schemaBuild(t, g.typeIndex, map[Type]bool{}, db, write)
	if err != nil {
		return "", err
	}
	if g.info.Units {
		s.M = 1
	}
	b, err := json.Marshal(s)
	return strings.TrimSpace(string(b)), err
}

// rowSchemaCall checks `rowSchema<T>()`, which only the library may write: the
// descriptor of a database row of type T, as a string constant, for Tdbc.map.
func (c *checker) rowSchemaCall(call *Call) (Type, error) {
	t, err := c.resolve(call.TypeArgs[0])
	if err != nil {
		return TypeInvalid, err
	}
	at := c.userSite(call.TypeArgs[0].Pos)
	if !isRecord(t) && (!t.IsObject() || t.IsClass()) {
		return TypeInvalid, c.errAt(at, "a row type must be an interface, an object type or a record, found %s", t)
	}
	if _, err := schemaOfMode(t, func(Type) int { return 0 }, map[Type]bool{}, true); err != nil {
		return TypeInvalid, c.errAt(at, "row type %s: %v", t, err)
	}
	c.lower(call, &Lowering{Schema: t, Rows: true})
	return TypeString, nil
}

// jsonSchemaCall checks `jsonSchemaOf<T>()`, which only the library may write:
// the JSON descriptor of T as a string constant, for fromJson; and
// `jsonWriteSchemaOf<T>()`, the one toJson writes by, which leaves private
// fields out instead of refusing them. The error names the user's instantiation, not the library line.
func (c *checker) jsonSchemaCall(call *Call) (Type, error) {
	t, err := c.resolve(call.TypeArgs[0])
	if err != nil {
		return TypeInvalid, err
	}
	write := call.Callee.(*Ident).Name == "jsonWriteSchemaOf"
	if _, err := schemaBuild(t, func(Type) int { return 0 }, map[Type]bool{}, false, write); err != nil {
		return TypeInvalid, c.errAt(c.userSite(call.TypeArgs[0].Pos), "%s cannot be read or written as JSON: %v", t, err)
	}
	c.lower(call, &Lowering{Schema: t, Write: write})
	return TypeString, nil
}

// userSite is the nearest place in the user's own code that led to an
// instantiation of library code: where `db.query<User>(...)` was written, not
// the line of the library that forwards the type. p itself when it is already
// outside the library.
func (c *checker) userSite(p Pos) Pos {
	if !isStdFile(fileName(p.File)) {
		return p
	}
	for in := c.cur; in != nil; in = in.parent {
		if !isStdFile(fileName(in.at.File)) {
			return in.at
		}
	}
	return p
}
