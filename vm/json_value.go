package vm

import "fmt"

// JsonValue <-> typed values (fromJson and toJson of tsv:decorators): the
// same schema and validator as JSON.parse<T>, with a JsonValue where the text
// would be.

// schemaFor parses and checks a descriptor once per program.
func (m *Machine) schemaFor(key string) (*jsonSchema, error) {
	if sch, ok := m.schemas[key]; ok {
		return sch, nil
	}
	sch, err := parseSchema(key)
	if err != nil {
		return nil, err
	}
	if err = sch.check(m); err != nil {
		return nil, err
	}
	m.schemas[key] = sch
	return sch, nil
}

// builder is schemaFor for a schema a value is built from: a partial one
// (toJson's) would leave fields unset, so it is refused.
func (m *Machine) builder(key string) (*jsonSchema, error) {
	sch, err := m.schemaFor(key)
	if err == nil && !sch.canBuild() {
		return nil, fmt.Errorf("malformed JSON schema: a partial schema cannot build a value")
	}
	return sch, err
}

// fieldOf reads the field called name of an object, or Null.
func fieldOf(o *Object, name string) Value {
	v, _, _ := o.field(name)
	return v
}

// nodeOf reads a JsonValue (null, boolean, number, string, JsonArray or
// JsonObject) as the node the validator takes.
func (m *Machine) nodeOf(v Value, depth int) (*jsonNode, error) {
	if depth > maxJSONDepth {
		return nil, jsonRange("JSON is nested more than %d levels deep", maxJSONDepth)
	}
	switch kindOf(v) {
	case KindNull:
		return &jsonNode{kind: 'z'}, nil
	case KindBool:
		return &jsonNode{kind: 'b', bool: asBool(v)}, nil
	case KindNumber:
		return &jsonNode{kind: 'n', num: asNum(v)}, nil
	case KindString:
		return &jsonNode{kind: 's', str: asStr(v)}, nil
	case KindObject:
		o := asObj(v)
		switch o.Shape.Info.Name {
		case "JsonArray":
			n := &jsonNode{kind: 'a'}
			for _, e := range asArr(fieldOf(o, "items")).Slots() {
				c, err := m.nodeOf(e, depth+1)
				if err != nil {
					return nil, err
				}
				n.elems = append(n.elems, c)
			}
			return n, nil
		case "JsonObject":
			n := &jsonNode{kind: 'o'}
			vals := asArr(fieldOf(o, "values")).Slots()
			for i, k := range asArr(fieldOf(o, "keys")).Slots() {
				c, err := m.nodeOf(vals[i], depth+1)
				if err != nil {
					return nil, err
				}
				n.keys = append(n.keys, asStr(k))
				n.values = append(n.values, c)
			}
			return n, nil
		}
	}
	return nil, jsonType("fromJson takes a JsonValue")
}

// holds reports whether the runtime value v is of the type of the schema,
// to pick the member of a union that describes it.
func (t *jsonSchema) holds(m *Machine, v Value, exact bool) bool {
	switch t.Kind {
	case "n":
		return kindOf(v) == KindNumber
	case "s":
		return kindOf(v) == KindString
	case "b":
		return kindOf(v) == KindBool
	case "z":
		return kindOf(v) == KindNull
	case "v":
		return true
	case "l":
		return kindOf(v) == kindOf(literalValue(t.Lit)) && jsonScalar(v) == jsonScalar(literalValue(t.Lit))
	case "a", "t":
		return kindOf(v) == KindArray
	case "o":
		if kindOf(v) != KindObject {
			return false
		}
		o := asObj(v)
		if exact {
			return o.Shape == m.shapes[t.Shape]
		}
		for _, f := range t.Fields {
			if _, _, ok := o.field(f.Name); !ok {
				return false
			}
		}
		return true
	case "u":
		for _, e := range t.Elems {
			if e.holds(m, v, exact) {
				return true
			}
		}
	}
	return false
}

// jsonScalar is a number, string or boolean as a comparable key.
func jsonScalar(v Value) any {
	switch kindOf(v) {
	case KindNumber:
		return asNum(v)
	case KindString:
		return asStr(v)
	case KindBool:
		return asBool(v)
	}
	return nil
}

func (m *Machine) jsonArray(items []Value) (Value, error) {
	cls := m.shapeNamed("JsonArray")
	if cls == nil {
		return Null, jsonType("JsonArray is not part of this program")
	}
	arr := m.newArr(len(items))
	arr.Elems = append(arr.Elems, items...)
	o := m.newObj(cls)
	setField(o, "items", Ref(arr))
	return Ref(o), nil
}

func (m *Machine) jsonObject(keys, vals []Value) (Value, error) {
	cls := m.shapeNamed("JsonObject")
	if cls == nil {
		return Null, jsonType("JsonObject is not part of this program")
	}
	ks, vs := m.newArr(len(keys)), m.newArr(len(vals))
	ks.Elems = append(ks.Elems, keys...)
	vs.Elems = append(vs.Elems, vals...)
	o := m.newObj(cls)
	setField(o, "keys", Ref(ks))
	setField(o, "values", Ref(vs))
	return Ref(o), nil
}

// toValue is the JsonValue of v, walking the schema: an object has the fields
// the schema names, in its order, and no others.
func (m *Machine) toValue(t *jsonSchema, v Value, depth int) (Value, error) {
	if depth > maxJSONDepth {
		return Null, jsonRange("maximum nesting depth exceeded (more than %d levels)", maxJSONDepth)
	}
	wrong := func() (Value, error) { return Null, jsonType("toJson: the value does not match its type") }
	switch t.Kind {
	case "n", "s", "b", "l", "v", "z":
		return v, nil
	case "a", "t":
		if kindOf(v) != KindArray {
			return wrong()
		}
		var items []Value
		for i, e := range asArr(v).Slots() {
			et := t.Elems[0]
			if t.Kind == "t" {
				et = t.Elems[i]
			}
			c, err := m.toValue(et, e, depth+1)
			if err != nil {
				return Null, err
			}
			items = append(items, c)
		}
		return m.jsonArray(items)
	case "o":
		if kindOf(v) != KindObject {
			return wrong()
		}
		var keys, vals []Value
		for _, f := range t.Fields {
			c, err := m.toValue(f.Type, fieldOf(asObj(v), f.Name), depth+1)
			if err != nil {
				return Null, err
			}
			keys, vals = append(keys, Str(f.Name)), append(vals, c)
		}
		return m.jsonObject(keys, vals)
	case "u":
		for _, exact := range []bool{true, false} {
			for _, e := range t.Elems {
				if e.holds(m, v, exact) {
					return m.toValue(e, v, depth)
				}
			}
		}
	}
	return wrong()
}
