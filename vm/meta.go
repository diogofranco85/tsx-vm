package vm

// Class metadata natives (stage 18): the static table of version 6 seen from
// the `decorators` module (stdlib/modules/decorators.tsv). Everything here is
// read-only; a decorator can attach metadata only through that module.

// metaClass validates a class id handed over by TSX-VM code.
func metaClass(m *Machine, v Value) (uint32, error) {
	n := asNum(v)
	if n < 1 || n >= float64(len(m.prog.Types)) || n != float64(uint32(n)) || m.prog.Types[uint32(n)].Kind != TypeClass {
		return 0, plainError(KindRangeError, "%s is not a class", FormatNumber(n))
	}
	return uint32(n), nil
}

// flattenRef appends a descriptor and its arguments, in pre-order: the name
// of each node to names, and its kind, nullability, class and argument count
// to shape.
func flattenRef(t TypeRefInfo, names *[]Value, shape *[]float64) {
	*names = append(*names, Str(t.Name))
	nullable := 0.0
	if t.Nullable {
		nullable = 1
	}
	*shape = append(*shape, float64(t.Kind), nullable, float64(t.Class), float64(len(t.Args)))
	for _, a := range t.Args {
		flattenRef(a, names, shape)
	}
}

func ctorRefs(m *Machine, id uint32) (names []Value, shape []float64) {
	shape = []float64{0}
	if meta := m.prog.classMeta(id); meta != nil {
		shape[0] = float64(len(meta.Ctor))
		for _, p := range meta.Ctor {
			flattenRef(p.Type, &names, &shape)
		}
	}
	return names, shape
}

// fieldRefs flattens the declared fields' types like ctorRefs does:
// shape[0] is the field count, names holds one name per field, then the type
// nodes (refNames/refShape layout) follow in field order.
func fieldRefs(m *Machine, id uint32) (fields []Value, readonly []float64, names []Value, shape []float64) {
	shape, readonly = []float64{0}, []float64{}
	if meta := m.prog.classMeta(id); meta != nil {
		shape[0] = float64(len(meta.Fields))
		for _, f := range meta.Fields {
			fields = append(fields, Str(f.Name))
			ro := 0.0
			if f.Readonly {
				ro = 1
			}
			readonly = append(readonly, ro)
			flattenRef(f.Type, &names, &shape)
		}
	}
	return fields, readonly, names, shape
}

func init() {
	register(map[string]NativeFunc{
		// Meta.fieldNames answers the names of the fields a class declares
		// itself (no inherited ones), Meta.fieldReadonly one 0/1 per field,
		// and Meta.fieldRefNames/Meta.fieldRefShape the types, flattened in
		// the layout of refNames/refShape.
		"Meta.fieldNames": func(m *Machine, a []Value) (Value, error) {
			id, err := metaClass(m, a[0])
			if err != nil {
				return Null, err
			}
			f, _, _, _ := fieldRefs(m, id)
			return Ref(&Array{Elems: f}), nil
		},
		"Meta.fieldReadonly": func(m *Machine, a []Value) (Value, error) {
			id, err := metaClass(m, a[0])
			if err != nil {
				return Null, err
			}
			_, ro, _, _ := fieldRefs(m, id)
			return Ref(&Array{nums: ro}), nil
		},
		"Meta.fieldRefNames": func(m *Machine, a []Value) (Value, error) {
			id, err := metaClass(m, a[0])
			if err != nil {
				return Null, err
			}
			_, _, n, _ := fieldRefs(m, id)
			return Ref(&Array{Elems: n}), nil
		},
		"Meta.fieldRefShape": func(m *Machine, a []Value) (Value, error) {
			id, err := metaClass(m, a[0])
			if err != nil {
				return Null, err
			}
			_, _, _, s := fieldRefs(m, id)
			return Ref(&Array{nums: s}), nil
		},
		"Meta.className": func(m *Machine, a []Value) (Value, error) {
			id, err := metaClass(m, a[0])
			if err != nil {
				return Null, err
			}
			return Str(m.prog.Types[id].Name), nil
		},
		// Meta.superOf answers the superclass's id, or 0 for a root class.
		"Meta.superOf": func(m *Machine, a []Value) (Value, error) {
			id, err := metaClass(m, a[0])
			if err != nil {
				return Null, err
			}
			return Num(float64(m.prog.Types[id].SuperIndex)), nil
		},
		// Meta.refNames and Meta.refShape describe the constructor
		// parameters: shape[0] is their count, then four numbers per node
		// (kind, nullable, class, argument count) in the order of refNames.
		"Meta.refNames": func(m *Machine, a []Value) (Value, error) {
			id, err := metaClass(m, a[0])
			if err != nil {
				return Null, err
			}
			names, _ := ctorRefs(m, id)
			return Ref(&Array{Elems: names}), nil
		},
		"Meta.refShape": func(m *Machine, a []Value) (Value, error) {
			id, err := metaClass(m, a[0])
			if err != nil {
				return Null, err
			}
			_, shape := ctorRefs(m, id)
			return Ref(&Array{nums: shape}), nil
		},
	}, true)
}

// providerOf finds the providers-table entry of a class, nil when the class
// is not injectable.
func providerOf(m *Machine, id uint32) *ProviderInfo {
	if meta := m.prog.classMeta(id); meta != nil {
		return meta.Provider
	}
	return nil
}

func init() {
	register(map[string]NativeFunc{
		// Meta.providerNums answers [] for a class that is not injectable,
		// else [lifecycle, eager, tags, provides, deps, then each interface
		// provided, then kind, type and optional of each dependency].
		"Meta.providerNums": func(m *Machine, a []Value) (Value, error) {
			id, err := metaClass(m, a[0])
			if err != nil {
				return Null, err
			}
			p := providerOf(m, id)
			if p == nil {
				return Ref(&Array{nums: []float64{}}), nil
			}
			eager := 0.0
			if p.Eager {
				eager = 1
			}
			out := []float64{float64(p.Lifecycle), eager, float64(len(p.Tags)), float64(len(p.Provides)), float64(len(p.Deps))}
			for _, t := range p.Provides {
				out = append(out, float64(t))
			}
			for _, d := range p.Deps {
				optional := 0.0
				if d.Optional {
					optional = 1
				}
				out = append(out, float64(d.Kind), float64(d.Type), optional)
			}
			return Ref(&Array{nums: out}), nil
		},
		// Meta.providerStrs answers the scope, the name, the tags and then
		// the token name of each dependency (empty unless by name).
		"Meta.providerStrs": func(m *Machine, a []Value) (Value, error) {
			id, err := metaClass(m, a[0])
			if err != nil {
				return Null, err
			}
			p := providerOf(m, id)
			if p == nil {
				return Ref(&Array{Elems: []Value{}}), nil
			}
			out := []Value{Str(p.Scope), Str(p.Name)}
			for _, t := range p.Tags {
				out = append(out, Str(t))
			}
			for _, d := range p.Deps {
				out = append(out, Str(d.Name))
			}
			return Ref(&Array{Elems: out}), nil
		},
		// Meta.typeName answers the name of any type table entry (a class or
		// an interface), for the chain of a dependency error.
		"Meta.typeName": func(m *Machine, a []Value) (Value, error) {
			n := asNum(a[0])
			if n < 1 || n >= float64(len(m.prog.Types)) || n != float64(uint32(n)) {
				return Null, plainError(KindRangeError, "%s is not a type", FormatNumber(n))
			}
			return Str(m.prog.Types[uint32(n)].Name), nil
		},
	}, true)
}
