package vm

// A UnitMap says which unit owns each item of a program that was compiled in
// unit mode (stage 55b, spec/decisions.md "Stage 55b"): the compiler builds it,
// Split reads it. The slices are parallel to Program.Functions, Types and
// Globals.
type UnitMap struct {
	Funcs, Types, Globals []UnitRef
	// Inits maps a unit id to its init function.
	Inits map[string]uint32
	// AllInits lists every init function in function order, with those of
	// the standard modules (they share the unit StdUnit, so Inits keeps only
	// one of them).
	AllInits []uint32
}

// Reserved unit ids.
const (
	// StdUnit owns every standard-library module.
	StdUnit = "@std"
	// EntryUnit owns the empty entry function of a unit-mode round, which no
	// unit keeps.
	EntryUnit = "@entry"
)

// UnitRef names the owner of one item.
type UnitRef struct {
	// Unit is the id of the owning unit (the module key; StdUnit for every
	// standard module). Empty for a Copy.
	Unit string
	// Key names the item stably across builds: "file:name" for functions
	// (image.go funcKeys), "file:Class" for classes, the global name for
	// globals.
	Key string
	// Copy marks an item nobody owns (a generic instance, an extension, a
	// compiler helper, a structural view): every unit that uses it carries a
	// copy, and linking merges them by Key.
	Copy bool
}
