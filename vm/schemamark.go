package vm

import (
	"regexp"
	"strconv"
	"strings"
)

// A JSON.parse<T> or row schema names the type table entries of the objects it
// builds ("t":N). A unit-mode build ends each schema with schemaMark, so Split
// can find the constants that hold one and renumber the types in them to the
// unit's own table, and LinkUnits to the linked program's (dropping the mark,
// which leaves the text a whole-program build writes).
const schemaMark = `,"m":1}`

var shapeRef = regexp.MustCompile(`"t":(\d+)`)

func isMarkedSchema(s string) bool {
	return strings.HasPrefix(s, `{"k":`) && strings.HasSuffix(s, schemaMark)
}

// renumberSchema rewrites the type indices of a marked schema through look; a
// type look does not have is an error.
func renumberSchema(s string, look func(uint32) (uint32, bool), keepMark bool) (string, bool) {
	good := true
	out := shapeRef.ReplaceAllStringFunc(s, func(m string) string {
		n, err := strconv.ParseUint(m[len(`"t":`):], 10, 32)
		if err != nil {
			good = false
			return m
		}
		j, ok := look(uint32(n))
		good = good && ok
		return `"t":` + strconv.FormatUint(uint64(j), 10)
	})
	if !keepMark {
		out = strings.TrimSuffix(out, schemaMark) + "}"
	}
	return out, good
}
