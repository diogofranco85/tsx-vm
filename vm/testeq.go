package vm

import (
	"bytes"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
)

// Equality and printing for the "test" module (stage 22); see spec/testing.md.

// sameValue is Object.is: NaN equals NaN, +0 and -0 differ, a string equals
// another with the same text, a heap value only itself.
func sameValue(a, b Value) bool {
	x, okx := numeric(a)
	y, oky := numeric(b)
	if okx && oky {
		if math.IsNaN(x) && math.IsNaN(y) {
			return true
		}
		return x == y && math.Signbit(x) == math.Signbit(y)
	}
	return strictEqual(a, b)
}

// numeric reads a number of any of the three numeric kinds.
func numeric(v Value) (float64, bool) {
	switch kindOf(v) {
	case KindNumber:
		return asNum(v), true
	case KindI32:
		return float64(asI32(v)), true
	case KindI64:
		return float64(asI64(v)), true
	}
	return 0, false
}

type pair struct{ a, b any }

// DeepEqual is `toEqual` (strict false) and `toStrictEqual` (strict true):
// arrays element by element, Map and Set as collections, any other object by
// its fields; strict also demands the same class. Leaves compare by sameValue.
func DeepEqual(a, b Value, strict bool) bool {
	return deepEq(a, b, strict, map[pair]bool{})
}

func deepEq(a, b Value, strict bool, seen map[pair]bool) bool {
	ka, kb := kindOf(a), kindOf(b)
	switch {
	case ka == KindArray && kb == KindArray:
		x, y := asArr(a), asArr(b)
		if x.Len() != y.Len() {
			return false
		}
		if seen[pair{x, y}] {
			return true
		}
		seen[pair{x, y}] = true
		for i := 0; i < x.Len(); i++ {
			if !deepEq(x.At(i), y.At(i), strict, seen) {
				return false
			}
		}
		return true
	case ka == KindObject && kb == KindObject:
		return objectsEqual(asObj(a), asObj(b), strict, seen)
	case ka == KindBytes && kb == KindBytes:
		return bytes.Equal(asBytes(a).B, asBytes(b).B)
	}
	return sameValue(a, b)
}

func objectsEqual(x, y *Object, strict bool, seen map[pair]bool) bool {
	if x == y {
		return true
	}
	if seen[pair{x, y}] {
		return true
	}
	seen[pair{x, y}] = true
	if strict && x.Shape != y.Shape {
		return false
	}
	if kx, vx, ok := mapEntries(x); ok {
		ky, vy, ok := mapEntries(y)
		return ok && entriesEqual(kx, vx, ky, vy, strict, seen)
	}
	if kx, _, ok := setEntries(x); ok {
		ky, _, ok := setEntries(y)
		return ok && entriesEqual(kx, nil, ky, nil, strict, seen)
	}
	if isError(x.Shape) && isError(y.Shape) {
		return x.str("name") == y.str("name") && x.str("message") == y.str("message")
	}
	if len(x.Shape.Info.Fields) != len(y.Shape.Info.Fields) {
		return false
	}
	for _, f := range x.Shape.Info.Fields {
		w, _, ok := y.field(f.Name)
		if !ok || !deepEq(x.Fields[f.Slot], w, strict, seen) {
			return false
		}
	}
	return true
}

// entriesEqual compares two collections ignoring order: every entry of one
// must pair with a distinct deeply equal entry of the other.
func entriesEqual(kx, vx, ky, vy []Value, strict bool, seen map[pair]bool) bool {
	if len(kx) != len(ky) {
		return false
	}
	used := make([]bool, len(ky))
	for i := range kx {
		found := false
		for j := range ky {
			if used[j] || !deepEq(kx[i], ky[j], strict, seen) {
				continue
			}
			if vx != nil && !deepEq(vx[i], vy[j], strict, seen) {
				continue
			}
			used[j], found = true, true
			break
		}
		if !found {
			return false
		}
	}
	return true
}

// mapEntries reads the live entries of a Map of stdlib/modules/collections.tsv,
// recognized by its name and private layout, as inspectWeb does for Headers.
func mapEntries(o *Object) (ks, vs []Value, ok bool) {
	if !isNamed(o, "Map") {
		return nil, nil, false
	}
	k, _, hasK := o.field("ks")
	v, _, hasV := o.field("vs")
	l, _, hasL := o.field("live")
	if !hasK || !hasV || !hasL {
		return nil, nil, false
	}
	keys, vals, live := asArr(k), asArr(v), asArr(l)
	for i := 0; i < keys.Len(); i++ {
		if asBool(live.At(i)) {
			ks, vs = append(ks, keys.At(i)), append(vs, vals.At(i))
		}
	}
	return ks, vs, true
}

// setEntries reads the elements of a Set, which keeps them in a Map.
func setEntries(o *Object) (ks, vs []Value, ok bool) {
	if !isNamed(o, "Set") {
		return nil, nil, false
	}
	inner, _, has := o.field("m")
	if !has {
		return nil, nil, false
	}
	io, isObj := tryObj(inner)
	if !isObj {
		return nil, nil, false
	}
	return mapEntries(io)
}

// Pretty renders v for an assertion message: on one line, or, when multi is
// set, one member per line so a line diff of two values is readable.
func Pretty(v Value, multi bool) string {
	var sb strings.Builder
	pretty(&sb, v, multi, 0, nil)
	return sb.String()
}

func pretty(sb *strings.Builder, v Value, multi bool, depth int, path []Value) {
	for _, p := range path {
		if p == v && header(v) != nil {
			sb.WriteString("[Circular]")
			return
		}
	}
	members := func(open, close string, n int, item func(i int)) {
		if n == 0 {
			sb.WriteString(open + close)
			return
		}
		if !multi {
			sb.WriteString(open + " ")
			for i := 0; i < n; i++ {
				if i > 0 {
					sb.WriteString(", ")
				}
				item(i)
			}
			sb.WriteString(" " + close)
			return
		}
		pad := strings.Repeat("  ", depth+1)
		sb.WriteString(open + "\n")
		for i := 0; i < n; i++ {
			sb.WriteString(pad)
			item(i)
			sb.WriteString(",\n")
		}
		sb.WriteString(strings.Repeat("  ", depth) + close)
	}
	sub := func(x Value) { pretty(sb, x, multi, depth+1, append(path, v)) }
	switch kindOf(v) {
	case KindString:
		sb.WriteString(strconv.Quote(asStr(v)))
	case KindNumber, KindI32, KindI64:
		x, _ := numeric(v)
		if x == 0 && math.Signbit(x) {
			sb.WriteString("-0")
		} else {
			sb.WriteString(FormatNumber(x))
		}
	case KindBigint:
		sb.WriteString((*big.Int).String(asBig(v)) + "n")
	case KindArray:
		a := asArr(v)
		members("[", "]", a.Len(), func(i int) { sub(a.At(i)) })
	case KindObject:
		prettyObject(sb, asObj(v), members, sub)
	case KindClosure:
		sb.WriteString(functionName(asClosure(v)))
	default:
		sb.WriteString(Inspect(v))
	}
}

func prettyObject(sb *strings.Builder, o *Object, members func(string, string, int, func(int)), sub func(Value)) {
	if isError(o.Shape) {
		sb.WriteString("[" + errorHeader(o) + "]")
		return
	}
	if ks, vs, ok := mapEntries(o); ok {
		members("Map {", "}", len(ks), func(i int) { sub(ks[i]); sb.WriteString(" => "); sub(vs[i]) })
		return
	}
	if ks, _, ok := setEntries(o); ok {
		members("Set {", "}", len(ks), func(i int) { sub(ks[i]) })
		return
	}
	if text, ok := inspectBytes(o); ok {
		sb.WriteString(text)
		return
	}
	name := ""
	if o.Shape.Info.Kind == TypeClass {
		name = o.Shape.Info.Name + " "
	}
	fields := o.Shape.Info.Fields
	members(name+"{", "}", len(fields), func(i int) {
		fmt.Fprintf(sb, "%s: ", fields[i].Name)
		sub(o.Fields[fields[i].Slot])
	})
}

// isNamed reports an instance of the class called name, generic or not
// (a Map<string, number> is named that way in the type table).
func isNamed(o *Object, name string) bool {
	n := o.Shape.Info.Name
	return n == name || strings.HasPrefix(n, name+"<")
}
