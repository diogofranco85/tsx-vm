package compiler

// Enums with data (stage 20). `enum Shape { Circle(r: number), Rect(w: number,
// h: number) }` declares one object type per variant, `{ $tag: "Circle"; r:
// number }`, and Shape as the union of them: the existing discriminated-union
// machinery does the rest (narrowing, exhaustive match, printing). `$tag` is
// the discriminant, written "Enum.Variant" so that two enums with a variant
// of the same name are never confused.

// declareDataEnum fills e when d has data variants; a plain enum is left to
// declareEnums.
func (c *checker) declareDataEnum(d *EnumDecl, e *enumInfo) error {
	data := false
	for _, m := range d.Members {
		data = data || m.Data
	}
	if !data {
		return nil
	}
	e.variants = map[string]*variantInfo{}
	var all []Type
	for _, m := range d.Members {
		if _, dup := e.variants[m.Name]; dup {
			return c.errAt(m.Pos, "duplicate enum member %q", m.Name)
		}
		if !m.Data || m.Value != nil {
			return c.errAt(m.Pos, "every member of an enum with data is a variant written with parentheses, e.g. '%s()'", m.Name)
		}
		tag := literalType(litInfo{base: TypeString, str: d.Name + "." + m.Name})
		members := []member{{Name: tagField, Type: tag, Readonly: true}}
		v := &variantInfo{}
		for _, f := range m.Fields {
			t, err := c.resolve(f.Type)
			if err != nil {
				return err
			}
			if f.Name == tagField {
				return c.errAt(f.Pos, "the field name %q is reserved", tagField)
			}
			v.fields = append(v.fields, f.Name)
			members = append(members, member{Name: f.Name, Type: t})
		}
		v.typ = ObjectOf(members)
		e.variants[m.Name] = v
		e.names = append(e.names, m.Name)
		all = append(all, v.typ)
	}
	e.count = len(all)
	e.typ = UnionOf(all)
	return nil
}

// variantCall checks `Shape.Circle(1)`: it builds the variant's object.
func (c *checker) variantCall(call *Call, m *Member, e *enumInfo) (Type, error) {
	v, ok := e.variants[m.Name]
	if !ok {
		return TypeInvalid, c.noProperty(m, "enum '"+e.name+"'")
	}
	if len(call.Args) != len(v.fields) {
		return TypeInvalid, c.errAt(call.Pos, "variant '%s.%s' expects %d argument(s), found %d", e.name, m.Name, len(v.fields), len(call.Args))
	}
	return c.buildVariant(call, call.Pos, e, m.Name, call.Args)
}

// variantValue checks `Shape.Empty`, a variant with no fields.
func (c *checker) variantValue(m *Member, e *enumInfo) (Type, error) {
	v, ok := e.variants[m.Name]
	if !ok {
		return TypeInvalid, c.noProperty(m, "enum '"+e.name+"'")
	}
	if len(v.fields) > 0 {
		return TypeInvalid, c.errAt(m.NamePos, "variant '%s.%s' has fields; construct it with '%s.%s(...)'", e.name, m.Name, e.name, m.Name)
	}
	return c.buildVariant(m, m.Pos, e, m.Name, nil)
}

// buildVariant lowers a construction to the object literal it stands for.
func (c *checker) buildVariant(at Expr, pos Pos, e *enumInfo, name string, args []Expr) (Type, error) {
	v := e.variants[name]
	lit := &ObjectLit{Pos: pos, Props: []ObjProp{{Name: tagField, NamePos: pos, Value: &StringLit{Pos: pos, Value: e.name + "." + name}}}}
	for i, f := range v.fields {
		lit.Props = append(lit.Props, ObjProp{Name: f, NamePos: args[i].Position(), Value: args[i]})
	}
	if _, err := c.expect(lit, v.typ); err != nil {
		return TypeInvalid, err
	}
	c.info.Desugar[at] = lit
	return e.typ, nil
}
