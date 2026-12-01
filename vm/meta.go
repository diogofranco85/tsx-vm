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

func init() {
	register(map[string]NativeFunc{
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
