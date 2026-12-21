package vm

import (
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
	"unicode/utf8"
)

// JSON natives (stage 13). The scanner and the validator are host code; the
// TSX-VM side (stdlib/modules/json.tsv) builds the typed values from the
// result. A schema is the static type T of JSON.parse<T>, written by the
// compiler as a compact string and parsed once per call site.

// jsonSchema is the static type T of a JSON.parse<T> call, which the
// compiler writes as JSON text: kind n s b z (primitives and null), v (any
// JSON value), a (array of Elems[0]), t (tuple), o (object of the Shape type
// table entry, with Fields), u (union) and l (literal Lit).
type jsonSchema struct {
	Kind   string        `json:"k"`
	Elems  []*jsonSchema `json:"e,omitempty"`
	Fields []jsonField   `json:"f,omitempty"`
	Shape  int           `json:"t,omitempty"`
	// Partial (w) leaves fields of the shape out: only toJson may write by it.
	Partial bool `json:"w,omitempty"`
	Lit     any  `json:"l,omitempty"`
	lit     string
	// db marks a database row schema (TDBC): it adds the kinds g (bigint) and
	// y (Uint8Array), d (Date), and lets a boolean be read from the integer 0 or 1.
	db bool
}

type jsonField struct {
	Name     string      `json:"n"`
	Optional bool        `json:"o,omitempty"`
	Type     *jsonSchema `json:"s"`
}

func parseSchema(src string) (*jsonSchema, error) {
	t := &jsonSchema{}
	if err := json.Unmarshal([]byte(src), t); err != nil {
		return nil, fmt.Errorf("malformed JSON schema: %v", err)
	}
	if err := t.wellFormed(); err != nil {
		return nil, err
	}
	t.prepare()
	return t, nil
}

// wellFormed rejects the nil children encoding/json leaves for a null or a
// missing member, which prepare and markDB would dereference.
func (t *jsonSchema) wellFormed() error {
	for _, e := range t.Elems {
		if e == nil {
			return fmt.Errorf("malformed JSON schema: a missing type")
		}
		if err := e.wellFormed(); err != nil {
			return err
		}
	}
	for _, f := range t.Fields {
		if f.Type == nil {
			return fmt.Errorf("malformed JSON schema: field %q has no type", f.Name)
		}
		if err := f.Type.wellFormed(); err != nil {
			return err
		}
	}
	return nil
}

// canBuild reports a schema that names every field of every shape, which a
// value can be built from.
func (t *jsonSchema) canBuild() bool {
	if t.Partial {
		return false
	}
	for _, e := range t.Elems {
		if !e.canBuild() {
			return false
		}
	}
	for _, f := range t.Fields {
		if !f.Type.canBuild() {
			return false
		}
	}
	return true
}

// check validates a schema, which is data of the image, against the program
// before anything is built from it: known kinds, the element counts each kind
// needs, and, for an object, a shape that exists, is not an interface (an
// instance of one has no itables) and has every field the schema names.
func (t *jsonSchema) check(m *Machine) error {
	if t == nil {
		return fmt.Errorf("malformed JSON schema: a missing type")
	}
	bad := func(format string, a ...any) error {
		return fmt.Errorf("malformed JSON schema: "+format, a...)
	}
	for _, e := range t.Elems {
		if err := e.check(m); err != nil {
			return err
		}
	}
	switch t.Kind {
	case "n", "s", "b", "z", "v", "l", "g", "y", "d":
	case "a":
		if len(t.Elems) != 1 {
			return bad("an array type needs one element type, found %d", len(t.Elems))
		}
	case "t":
	case "u":
		if len(t.Elems) == 0 {
			return bad("a union of no types")
		}
	case "o":
		if t.Shape <= 0 || t.Shape >= len(m.shapes) {
			return bad("shape %d is not in the type table", t.Shape)
		}
		info := m.shapes[t.Shape].Info
		if info.Kind == TypeInterface {
			return bad("shape %d (%s) is an interface, not a type that can be built", t.Shape, info.Name)
		}
		for _, f := range t.Fields {
			if err := f.Type.check(m); err != nil {
				return err
			}
			found := false
			for _, sf := range info.Fields {
				found = found || sf.Name == f.Name && int(sf.Slot) < len(info.Fields)
			}
			if !found {
				return bad("%s has no field %q", info.Name, f.Name)
			}
		}
		// Every field of the shape is named, so build leaves no slot unset;
		// a partial schema (toJson) is the one that may name fewer.
		for _, sf := range info.Fields {
			if t.Partial {
				break
			}
			named := false
			for _, f := range t.Fields {
				named = named || f.Name == sf.Name
			}
			if !named {
				return bad("%s: the field %q is not in the schema", info.Name, sf.Name)
			}
		}
	default:
		return bad("unknown kind %q", t.Kind)
	}
	return nil
}

// markDB turns the schema into a database row schema, throughout.
func (t *jsonSchema) markDB() {
	t.db = true
	for _, e := range t.Elems {
		e.markDB()
	}
	for _, f := range t.Fields {
		f.Type.markDB()
	}
}

// prepare computes the canonical text of every literal.
func (t *jsonSchema) prepare() {
	if t.Kind == "l" {
		switch v := t.Lit.(type) {
		case float64:
			t.lit = FormatNumber(v)
		case string:
			t.lit = strconv.Quote(v)
		case bool:
			t.lit = strconv.FormatBool(v)
		}
	}
	for _, e := range t.Elems {
		e.prepare()
	}
	for _, f := range t.Fields {
		f.Type.prepare()
	}
}

// jsonNode is a parsed JSON value, before it becomes a heap value.
type jsonNode struct {
	kind   byte // n s b z a o; g (bigint) and y (bytes) only in a database row
	num    float64
	isInt  bool  // a database INTEGER that fits a number exactly
	val    Value // the cell itself, for g and y (a database row)
	str    string
	bool   bool
	elems  []*jsonNode
	keys   []string
	values []*jsonNode
}

// scanJSON parses text as RFC 8259 JSON, with JS's error positions.
func scanJSON(text string) (*jsonNode, error) { return scanJSONIn(nil, text) }

// jsonNodeCost is what a parsed node costs the host (the struct, its slot in
// the parent's slice), for the memory budget.
const jsonNodeCost = 160

// scanJSONIn is scanJSON under m's --max-memory: the tree is charged as it is
// built, so a 10 MB text of empty arrays fails before it takes 1.4 GB.
func scanJSONIn(m *Machine, text string) (*jsonNode, error) {
	s := &jsonScanner{s: text, m: m}
	s.ws()
	n, err := s.value(0)
	if err != nil {
		return nil, err
	}
	s.ws()
	if s.i < len(s.s) {
		return nil, s.unexpected()
	}
	return n, nil
}

type jsonScanner struct {
	s     string
	i     int
	m     *Machine
	nodes int
}

const maxJSONDepth = 512

func (s *jsonScanner) ws() {
	for s.i < len(s.s) && (s.s[s.i] == ' ' || s.s[s.i] == '\t' || s.s[s.i] == '\n' || s.s[s.i] == '\r') {
		s.i++
	}
}

func (s *jsonScanner) unexpected() error {
	if s.i >= len(s.s) {
		return jsonSyntax("Unexpected end of JSON input")
	}
	r, _ := utf8.DecodeRuneInString(s.s[s.i:])
	return jsonSyntax("Unexpected token %s in JSON at position %d", string(r), s.i)
}

func (s *jsonScanner) value(depth int) (*jsonNode, error) {
	if depth > maxJSONDepth {
		return nil, jsonRange("JSON is nested more than %d levels deep", maxJSONDepth)
	}
	if s.i >= len(s.s) {
		return nil, s.unexpected()
	}
	if s.nodes++; s.nodes&0x3ff == 0 {
		if err := s.m.fitsErr(s.nodes * jsonNodeCost); err != nil {
			return nil, err
		}
	}
	switch c := s.s[s.i]; {
	case c == '{':
		return s.object(depth)
	case c == '[':
		return s.array(depth)
	case c == '"':
		str, err := s.str()
		return &jsonNode{kind: 's', str: str}, err
	case c == '-' || (c >= '0' && c <= '9'):
		return s.number()
	}
	for _, lit := range []struct {
		text string
		node jsonNode
	}{{"true", jsonNode{kind: 'b', bool: true}}, {"false", jsonNode{kind: 'b'}}, {"null", jsonNode{kind: 'z'}}} {
		if strings.HasPrefix(s.s[s.i:], lit.text) {
			s.i += len(lit.text)
			n := lit.node
			return &n, nil
		}
	}
	return nil, s.unexpected()
}

func (s *jsonScanner) number() (*jsonNode, error) {
	start := s.i
	if s.s[s.i] == '-' {
		s.i++
	}
	digits := func() int {
		n := 0
		for s.i < len(s.s) && s.s[s.i] >= '0' && s.s[s.i] <= '9' {
			s.i++
			n++
		}
		return n
	}
	switch {
	case s.i < len(s.s) && s.s[s.i] == '0':
		s.i++
	case digits() == 0:
		return nil, s.unexpected()
	}
	if s.i < len(s.s) && s.s[s.i] == '.' {
		s.i++
		if digits() == 0 {
			return nil, s.unexpected()
		}
	}
	if s.i < len(s.s) && (s.s[s.i] == 'e' || s.s[s.i] == 'E') {
		s.i++
		if s.i < len(s.s) && (s.s[s.i] == '+' || s.s[s.i] == '-') {
			s.i++
		}
		if digits() == 0 {
			return nil, s.unexpected()
		}
	}
	f, err := strconv.ParseFloat(s.s[start:s.i], 64)
	if err != nil && !math.IsInf(f, 0) {
		return nil, jsonSyntax("Invalid number in JSON at position %d", start)
	}
	return &jsonNode{kind: 'n', num: f}, nil
}

func (s *jsonScanner) str() (string, error) {
	s.i++ // opening quote
	var sb strings.Builder
	for {
		if s.i >= len(s.s) {
			return "", jsonSyntax("Unterminated string in JSON at position %d", s.i)
		}
		c := s.s[s.i]
		switch {
		case c == '"':
			s.i++
			return sb.String(), nil
		case c < 0x20:
			return "", jsonSyntax("Bad control character in string literal in JSON at position %d", s.i)
		case c != '\\':
			sb.WriteByte(c)
			s.i++
			continue
		}
		s.i++
		if s.i >= len(s.s) {
			return "", jsonSyntax("Unterminated string in JSON at position %d", s.i)
		}
		e := s.s[s.i]
		s.i++
		switch e {
		case '"', '\\', '/':
			sb.WriteByte(e)
		case 'b':
			sb.WriteByte('\b')
		case 'f':
			sb.WriteByte('\f')
		case 'n':
			sb.WriteByte('\n')
		case 'r':
			sb.WriteByte('\r')
		case 't':
			sb.WriteByte('\t')
		case 'u':
			r, err := s.hex4()
			if err != nil {
				return "", err
			}
			if r >= 0xd800 && r < 0xdc00 && strings.HasPrefix(s.s[s.i:], "\\u") {
				save := s.i
				s.i += 2
				if lo, err := s.hex4(); err == nil && lo >= 0xdc00 && lo < 0xe000 {
					r = 0x10000 + (r-0xd800)<<10 + (lo - 0xdc00)
				} else {
					s.i = save
				}
			}
			sb.WriteRune(r)
		default:
			return "", jsonSyntax("Bad escaped character in JSON at position %d", s.i-1)
		}
	}
}

func (s *jsonScanner) hex4() (rune, error) {
	if s.i+4 > len(s.s) {
		return 0, jsonSyntax("Bad Unicode escape in JSON at position %d", s.i)
	}
	v, err := strconv.ParseUint(s.s[s.i:s.i+4], 16, 32)
	if err != nil {
		return 0, jsonSyntax("Bad Unicode escape in JSON at position %d", s.i)
	}
	s.i += 4
	return rune(v), nil
}

func (s *jsonScanner) array(depth int) (*jsonNode, error) {
	s.i++
	n := &jsonNode{kind: 'a'}
	s.ws()
	if s.i < len(s.s) && s.s[s.i] == ']' {
		s.i++
		return n, nil
	}
	for {
		s.ws()
		e, err := s.value(depth + 1)
		if err != nil {
			return nil, err
		}
		n.elems = append(n.elems, e)
		s.ws()
		if s.i < len(s.s) && s.s[s.i] == ',' {
			s.i++
			continue
		}
		if s.i < len(s.s) && s.s[s.i] == ']' {
			s.i++
			return n, nil
		}
		return nil, s.unexpected()
	}
}

func (s *jsonScanner) object(depth int) (*jsonNode, error) {
	s.i++
	n := &jsonNode{kind: 'o'}
	var seen map[string]int
	s.ws()
	if s.i < len(s.s) && s.s[s.i] == '}' {
		s.i++
		return n, nil
	}
	for {
		s.ws()
		if s.i >= len(s.s) || s.s[s.i] != '"' {
			return nil, s.unexpected()
		}
		k, err := s.str()
		if err != nil {
			return nil, err
		}
		s.ws()
		if s.i >= len(s.s) || s.s[s.i] != ':' {
			return nil, s.unexpected()
		}
		s.i++
		s.ws()
		v, err := s.value(depth + 1)
		if err != nil {
			return nil, err
		}
		// A repeated key keeps the last value, as in JS. Past 8 keys an index
		// map keeps this linear (a 1 MB object of distinct keys took 9 s).
		dup := false
		if seen == nil && len(n.keys) >= 8 {
			seen = make(map[string]int, 2*len(n.keys))
			for i, ek := range n.keys {
				seen[ek] = i
			}
		}
		if seen != nil {
			if i, ok := seen[k]; ok {
				n.values[i], dup = v, true
			} else {
				seen[k] = len(n.keys)
			}
		} else {
			for i, ek := range n.keys {
				if ek == k {
					n.values[i], dup = v, true
				}
			}
		}
		if !dup {
			n.keys = append(n.keys, k)
			n.values = append(n.values, v)
		}
		s.ws()
		if s.i < len(s.s) && s.s[s.i] == ',' {
			s.i++
			continue
		}
		if s.i < len(s.s) && s.s[s.i] == '}' {
			s.i++
			return n, nil
		}
		return nil, s.unexpected()
	}
}

// describe names the JSON type of a node the way a validator error does.
func (n *jsonNode) describe() string {
	switch n.kind {
	case 'n':
		return "number"
	case 's':
		return "string"
	case 'b':
		return "boolean"
	case 'z':
		return "null"
	case 'a':
		return "array"
	case 'g':
		return "bigint"
	case 'y':
		return "Uint8Array"
	}
	return "object"
}

// canon is the canonical text of a node, to compare against a literal.
func (n *jsonNode) canon() string {
	switch n.kind {
	case 'n':
		return FormatNumber(n.num)
	case 's':
		return strconv.Quote(n.str)
	case 'b':
		return strconv.FormatBool(n.bool)
	case 'z':
		return "null"
	}
	return ""
}

// validate checks node against the schema, returning the error text with the
// path of the first bad field: `$.items[2].id: expected number, found string`.
func (t *jsonSchema) validate(n *jsonNode, path string) string {
	bad := func(want string) string { return fmt.Sprintf("%s: expected %s, found %s", path, want, n.found()) }
	switch t.Kind {
	case "v":
		return ""
	case "n", "s", "b", "z":
		if string(n.kind) == t.Kind {
			return ""
		}
		if t.db && t.Kind == "b" && n.kind == 'n' && n.isInt && (n.num == 0 || n.num == 1) {
			return ""
		}
		return bad(t.word())
	case "g":
		if n.kind == 'g' || (n.kind == 'n' && n.isInt) {
			return ""
		}
		return bad("bigint")
	case "d":
		switch {
		case n.kind == 's' && !math.IsNaN(parseDate(n.str)):
			return ""
		case n.kind == 'n' && math.Abs(n.num) <= 8.64e15:
			return ""
		case n.kind == 's':
			return fmt.Sprintf("%s: expected a date (ISO text or epoch milliseconds), found text '%s'", path, n.str)
		}
		return bad("a date (ISO text or epoch milliseconds)")
	case "y":
		if n.kind == 'y' {
			return ""
		}
		return bad("Uint8Array")
	case "l":
		if n.canon() == t.lit {
			return ""
		}
		return bad(t.lit)
	case "a":
		if n.kind != 'a' {
			return bad("array")
		}
		for i, e := range n.elems {
			if msg := t.Elems[0].validate(e, fmt.Sprintf("%s[%d]", path, i)); msg != "" {
				return msg
			}
		}
		return ""
	case "t":
		if n.kind != 'a' {
			return bad("array")
		}
		if len(n.elems) != len(t.Elems) {
			return fmt.Sprintf("%s: expected an array of %d elements, found %d", path, len(t.Elems), len(n.elems))
		}
		for i, e := range n.elems {
			if msg := t.Elems[i].validate(e, fmt.Sprintf("%s[%d]", path, i)); msg != "" {
				return msg
			}
		}
		return ""
	case "o":
		if n.kind != 'o' {
			return bad("object")
		}
		for _, f := range t.Fields {
			v := n.field(f.Name)
			if v == nil {
				if f.Optional {
					continue
				}
				return fmt.Sprintf("%s.%s: missing field", path, f.Name)
			}
			if msg := f.Type.validate(v, path+"."+f.Name); msg != "" {
				return msg
			}
		}
		return ""
	case "u":
		for _, e := range t.Elems {
			if e.validate(n, path) == "" {
				return ""
			}
		}
		return bad(t.word())
	}
	return ""
}

// field is the value of key k of an object node, or nil.
func (n *jsonNode) field(k string) *jsonNode {
	for i, ek := range n.keys {
		if ek == k {
			return n.values[i]
		}
	}
	return nil
}

// found describes a node in an error: its JSON type.
func (n *jsonNode) found() string { return n.describe() }

// word names the type a schema stands for, in an error.
func (t *jsonSchema) word() string {
	switch t.Kind {
	case "n":
		return "number"
	case "s":
		return "string"
	case "b":
		return "boolean"
	case "z":
		return "null"
	case "a":
		return "array"
	case "t":
		return "tuple"
	case "o":
		return "object"
	case "g":
		return "bigint"
	case "y":
		return "Uint8Array"
	case "d":
		return "Date"
	case "l":
		return t.lit
	case "u":
		parts := make([]string, len(t.Elems))
		for i, e := range t.Elems {
			parts[i] = e.word()
		}
		return strings.Join(parts, " | ")
	}
	return "value"
}

// --- building values ---

func init() {
	register(map[string]NativeFunc{
		// Json.parse(text, schema) validates text against the schema and
		// builds the typed value; Json.any(text) builds a JsonValue.
		"Json.parse": func(m *Machine, a []Value) (Value, error) {
			n, err := scanJSONIn(m, asStr(a[0]))
			if err != nil {
				return Null, err
			}
			sch, err := m.builder(asStr(a[1]))
			if err != nil {
				return Null, err
			}
			if msg := sch.validate(n, "$"); msg != "" {
				return Null, jsonType("%s", msg)
			}
			return m.build(sch, n), nil
		},
		// Json.fromValue(value, schema) validates a JsonValue like Json.parse
		// does a text, and builds the typed value.
		"Json.fromValue": func(m *Machine, a []Value) (Value, error) {
			sch, err := m.builder(asStr(a[1]))
			if err != nil {
				return Null, err
			}
			n, err := m.nodeOf(a[0], 0)
			if err != nil {
				return Null, err
			}
			if msg := sch.validate(n, "$"); msg != "" {
				return Null, jsonType("%s", msg)
			}
			return m.build(sch, n), nil
		},
		// Json.toValue(obj, schema) is the JsonValue of obj as the schema
		// describes it: only the fields it names.
		"Json.toValue": func(m *Machine, a []Value) (Value, error) {
			sch, err := m.schemaFor(asStr(a[1]))
			if err != nil {
				return Null, err
			}
			return m.toValue(sch, a[0], 0)
		},
		"Json.any": func(m *Machine, a []Value) (Value, error) {
			n, err := scanJSONIn(m, asStr(a[0]))
			if err != nil {
				return Null, err
			}
			return m.buildAny(n)
		},
		"Json.stringify": func(m *Machine, a []Value) (Value, error) {
			indent := ""
			switch kindOf(a[1]) {
			case KindNumber:
				indent = strings.Repeat(" ", int(math.Max(0, math.Min(10, toInteger(asNum(a[1]))))))
			case KindString:
				indent = asStr(a[1])
				if len(indent) > 10 {
					indent = indent[:10]
				}
			}
			var sb strings.Builder
			ok, err := stringifyValue(&sb, a[0], indent, "", nil)
			if err != nil {
				return Null, err
			}
			if !ok {
				return Null, jsonType("a function cannot be converted to JSON")
			}
			return Str(sb.String()), nil
		},
	}, true)
}

// shapeNamed finds a class of the type table by name.
func (m *Machine) shapeNamed(name string) *Shape {
	for i, s := range m.shapes {
		if i != 0 && s.Info.Kind == TypeClass && s.Info.Name == name {
			return s
		}
	}
	return nil
}

// dateValue is a Date instance (stdlib/modules/date.tsv, field t) for a text
// or number node the "d" schema validated.
func (m *Machine) dateValue(n *jsonNode) Value {
	cls := m.shapeNamed("Date")
	if cls == nil {
		return Null
	}
	ms := math.Trunc(n.num)
	if n.kind == 's' {
		ms = parseDate(n.str)
	}
	o := m.newObj(cls)
	setField(o, "t", Num(ms))
	return Ref(o)
}

func (m *Machine) newObj(s *Shape) *Object {
	o := &Object{Shape: s, Fields: make([]Value, len(s.Info.Fields))}
	m.heap.register(Ref(o))
	return o
}

func (m *Machine) newArr(n int) *Array {
	a := &Array{Elems: make([]Value, 0, n)}
	m.heap.register(Ref(a))
	return a
}

// build makes the value of a node the schema validated. A native may not
// fail the collector, so every value is registered as it is made.
func (m *Machine) build(t *jsonSchema, n *jsonNode) Value {
	switch t.Kind {
	case "n":
		return Num(n.num)
	case "g":
		if n.kind == 'g' {
			return n.val
		}
		b := Big(new(big.Int).SetInt64(int64(n.num)))
		m.heap.register(b)
		return b
	case "y":
		return n.val
	case "d":
		return m.dateValue(n)
	case "s":
		return Str(n.str)
	case "b":
		if n.kind == 'n' {
			return Bool(n.num == 1)
		}
		return Bool(n.bool)
	case "z":
		return Null
	case "l":
		return literalValue(t.Lit)
	case "v":
		v, _ := m.buildAny(n)
		return v
	case "a":
		if t.Elems[0].Kind == "n" {
			// The node was validated, so every element is a number.
			a := &Array{nums: make([]float64, len(n.elems))}
			for i, e := range n.elems {
				a.nums[i] = e.num
			}
			m.heap.register(Ref(a))
			return Ref(a)
		}
		a := m.newArr(len(n.elems))
		for _, e := range n.elems {
			a.Elems = append(a.Elems, m.build(t.Elems[0], e))
		}
		return Ref(a)
	case "t":
		a := m.newArr(len(n.elems))
		for i, e := range n.elems {
			a.Elems = append(a.Elems, m.build(t.Elems[i], e))
		}
		return Ref(a)
	case "o":
		o := m.newObj(m.shapes[t.Shape])
		for _, f := range t.Fields {
			if v := n.field(f.Name); v != nil {
				setField(o, f.Name, m.build(f.Type, v))
			}
		}
		return Ref(o)
	case "u":
		for _, e := range t.Elems {
			if e.validate(n, "$") == "" {
				return m.build(e, n)
			}
		}
	}
	return Null
}

// literalValue is a schema literal, as encoding/json decoded it, as a Value.
func literalValue(v any) Value {
	switch x := v.(type) {
	case float64:
		return Num(x)
	case string:
		return Str(x)
	case bool:
		return Bool(x)
	}
	return Null
}

// setField stores v in the field called name; a class of that name without
// the field (a user's own `Date`, or a crafted image) is left as it is.
func setField(o *Object, name string, v Value) {
	if _, slot, ok := o.field(name); ok {
		o.Fields[slot] = v
	}
}

// buildAny makes a JsonValue: null, boolean, number and string as they are,
// arrays and objects as the JsonArray and JsonObject classes of json.tsv.
func (m *Machine) buildAny(n *jsonNode) (Value, error) {
	switch n.kind {
	case 'n':
		return Num(n.num), nil
	case 's':
		return Str(n.str), nil
	case 'b':
		return Bool(n.bool), nil
	case 'z':
		return Null, nil
	}
	if n.kind == 'a' {
		cls := m.shapeNamed("JsonArray")
		if cls == nil {
			return Null, jsonType("JsonArray is not part of this program")
		}
		items := m.newArr(len(n.elems))
		o := m.newObj(cls)
		setField(o, "items", Ref(items))
		for _, e := range n.elems {
			v, err := m.buildAny(e)
			if err != nil {
				return Null, err
			}
			items.Elems = append(items.Elems, v)
		}
		return Ref(o), nil
	}
	cls := m.shapeNamed("JsonObject")
	if cls == nil {
		return Null, jsonType("JsonObject is not part of this program")
	}
	keys, vals := m.newArr(len(n.keys)), m.newArr(len(n.keys))
	o := m.newObj(cls)
	setField(o, "keys", Ref(keys))
	setField(o, "values", Ref(vals))
	for i, k := range n.keys {
		v, err := m.buildAny(n.values[i])
		if err != nil {
			return Null, err
		}
		keys.Elems = append(keys.Elems, Str(k))
		vals.Elems = append(vals.Elems, v)
	}
	return Ref(o), nil
}

// --- JSON.stringify ---

// jsonQuote writes a string the way JSON.stringify does.
func jsonQuote(sb *strings.Builder, s string) {
	sb.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"':
			sb.WriteString(`\"`)
		case r == '\\':
			sb.WriteString(`\\`)
		case r == '\b':
			sb.WriteString(`\b`)
		case r == '\f':
			sb.WriteString(`\f`)
		case r == '\n':
			sb.WriteString(`\n`)
		case r == '\r':
			sb.WriteString(`\r`)
		case r == '\t':
			sb.WriteString(`\t`)
		case r < 0x20:
			fmt.Fprintf(sb, `\u%04x`, r)
		default:
			sb.WriteRune(r)
		}
	}
	sb.WriteByte('"')
}

// maxStringifyDepth bounds the nesting JSON.stringify follows; the writer
// recurses on the host stack, so an adversarial value must hit this first.
const maxStringifyDepth = 10000

// jsonWalk is the containers stringify is inside of (a set, so cycle
// detection is O(1) per value) and how deep it is.
type jsonWalk struct {
	on    map[Value]struct{}
	depth int
}

// enter records container v, failing on a cycle or on too deep a nesting;
// the caller calls leave when it is done with v.
func (w *jsonWalk) enter(v Value) error {
	if _, cyc := w.on[v]; cyc {
		return jsonType("Converting circular structure to JSON")
	}
	if w.depth >= maxStringifyDepth {
		return jsonRange("maximum nesting depth exceeded (more than %d levels)", maxStringifyDepth)
	}
	w.on[v] = struct{}{}
	w.depth++
	return nil
}

func (w *jsonWalk) leave(v Value) {
	delete(w.on, v)
	w.depth--
}

// jsonSkips reports a value JSON leaves out: an object omits it and an array
// writes null.
func jsonSkips(v Value) bool {
	switch kindOf(v) {
	case KindClosure, KindPromise, KindGen:
		return true
	}
	return false
}

// stringifyValue writes v as JSON. It reports false for a value JSON skips
// (a function), which an object omits and an array writes as null. w tracks
// the containers being written; nil starts a fresh walk.
func stringifyValue(sb *strings.Builder, v Value, indent, cur string, w *jsonWalk) (bool, error) {
	if w == nil {
		w = &jsonWalk{on: map[Value]struct{}{}}
	}
	next, nl := cur, ""
	if indent != "" {
		next = cur + indent
		nl = "\n"
	}
	colon := ":"
	if indent != "" {
		colon = ": "
	}
	switch kindOf(v) {
	case KindNull:
		sb.WriteString("null")
	case KindBool:
		sb.WriteString(strconv.FormatBool(asBool(v)))
	case KindNumber:
		if x := asNum(v); math.IsNaN(x) || math.IsInf(x, 0) {
			sb.WriteString("null")
		} else {
			sb.WriteString(FormatNumber(x))
		}
	case KindI32, KindI64:
		sb.WriteString(Format(v))
	case KindString:
		jsonQuote(sb, asStr(v))
	case KindBigint:
		return false, jsonType("Do not know how to serialize a BigInt")
	case KindClosure, KindPromise, KindGen:
		return false, nil
	case KindArray:
		if err := w.enter(v); err != nil {
			return false, err
		}
		defer w.leave(v)
		return true, writeList(sb, asArr(v).Slots(), indent, cur, w)
	case KindObject:
		if err := w.enter(v); err != nil {
			return false, err
		}
		defer w.leave(v)
		return true, writeObject(sb, asObj(v), indent, cur, next, nl, colon, w)
	}
	return true, nil
}

func writeList(sb *strings.Builder, elems []Value, indent, cur string, w *jsonWalk) error {
	if len(elems) == 0 {
		sb.WriteString("[]")
		return nil
	}
	next, nl := cur, ""
	if indent != "" {
		next, nl = cur+indent, "\n"
	}
	sb.WriteString("[" + nl)
	for i, e := range elems {
		if i > 0 {
			sb.WriteString("," + nl)
		}
		sb.WriteString(next)
		if jsonSkips(e) {
			sb.WriteString("null")
			continue
		}
		if _, err := stringifyValue(sb, e, indent, next, w); err != nil {
			return err
		}
	}
	sb.WriteString(nl + cur + "]")
	return nil
}

func writeObject(sb *strings.Builder, o *Object, indent, cur, next, nl, colon string, w *jsonWalk) error {
	if bs, isBuf, ok := bytesJSON(o); ok {
		// Node: a Buffer is {"type":"Buffer","data":[...]}, a Uint8Array
		// an object keyed by index.
		elems := make([]Value, len(bs.B))
		for i, b := range bs.B {
			elems[i] = Num(float64(b))
		}
		if isBuf {
			return writeEntries(sb, []Value{Str("type"), Str("data")}, []Value{Str("Buffer"), Ref(&Array{Elems: elems})}, indent, cur, next, nl, colon, w)
		}
		keys := make([]Value, len(elems))
		for i := range keys {
			keys[i] = Str(strconv.Itoa(i))
		}
		return writeEntries(sb, keys, elems, indent, cur, next, nl, colon, w)
	}
	// A Map or Set has no own enumerable properties in JS, so it serializes
	// as {} whatever it holds; its fields here are the implementation's.
	if isCollection(o.Shape.Info) {
		sb.WriteString("{}")
		return nil
	}
	switch o.Shape.Info.Name {
	case "JsonArray":
		items, _, _ := o.field("items")
		return writeList(sb, asArr(items).Slots(), indent, cur, w)
	case "JsonObject":
		ks, _, _ := o.field("keys")
		vs, _, _ := o.field("values")
		return writeEntries(sb, asArr(ks).Slots(), asArr(vs).Slots(), indent, cur, next, nl, colon, w)
	}
	keys := make([]Value, 0, len(o.Shape.Info.Fields))
	vals := make([]Value, 0, len(o.Shape.Info.Fields))
	for _, f := range o.Shape.Info.Fields {
		keys = append(keys, Str(f.Name))
		vals = append(vals, o.Fields[f.Slot])
	}
	return writeEntries(sb, keys, vals, indent, cur, next, nl, colon, w)
}

func writeEntries(sb *strings.Builder, keys, vals []Value, indent, cur, next, nl, colon string, w *jsonWalk) error {
	n := 0
	for i, k := range keys {
		if jsonSkips(vals[i]) {
			continue // a function-valued property is omitted, as in JS
		}
		if n == 0 {
			sb.WriteString("{" + nl)
		} else {
			sb.WriteString("," + nl)
		}
		n++
		sb.WriteString(next)
		jsonQuote(sb, asStr(k))
		sb.WriteString(colon)
		if _, err := stringifyValue(sb, vals[i], indent, next, w); err != nil {
			return err
		}
	}
	if n == 0 {
		sb.WriteString("{}")
		return nil
	}
	sb.WriteString(nl + cur + "}")
	return nil
}

// The JSON natives report errors as written, without the native's name in
// front, because the messages mimic V8's.
func jsonSyntax(format string, a ...any) error {
	return &kindError{kind: KindSyntaxError, msg: fmt.Sprintf(format, a...), plain: true}
}
func jsonType(format string, a ...any) error {
	return &kindError{kind: KindTypeError, msg: fmt.Sprintf(format, a...), plain: true}
}
func jsonRange(format string, a ...any) error {
	return &kindError{kind: KindRangeError, msg: fmt.Sprintf(format, a...), plain: true}
}

// isCollection reports an instance of the standard Map or Set. The class
// name carries its type arguments (`Map<string, number>`), and a user class
// may also be called Map, so the standard classes are recognized by their
// private layout (stdlib/modules/collections.tsv) as well as their name.
//
// ponytail: matching the layout ties this to collections.tsv; a "standard
// library" flag in the type table would be exact, at the cost of a format
// change.
func isCollection(t *TypeInfo) bool {
	base, _, _ := strings.Cut(t.Name, "<")
	names := make([]string, len(t.Fields))
	for i, f := range t.Fields {
		names[i] = f.Name
	}
	layout := strings.Join(names, ",")
	return (base == "Map" && layout == "ks,vs,live,table,dead,size") ||
		(base == "Set" && layout == "m,size")
}
