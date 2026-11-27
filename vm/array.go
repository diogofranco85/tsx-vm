package vm

import (
	"math"
	"sort"
)

var arrayNatives = map[string]NativeFunc{
	"Array.pop":         arrFn(arrPop),
	"Array.shift":       arrFn(arrShift),
	"Array.unshift":     arrFn(arrUnshift),
	"Array.at":          arrFn(arrAt),
	"Array.slice":       arrFn(arrSlice),
	"Array.concat":      arrFn(arrConcat),
	"Array.indexOf":     arrFn(arrIndexOf),
	"Array.lastIndexOf": arrFn(arrLastIndexOf),
	"Array.includes":    arrFn(arrIncludes),
	"Array.join":        arrFn(arrJoin),
	"Array.reverse":     arrFn(arrReverse),
	"Array.fill":        arrFn(arrFill),
	"Array.sortNumbers": arrFn(arrSortNumbers),
	"Array.sortStrings": arrFn(arrSortStrings),
	"Array.reduce":      reduceSeed(func(a *Array) Value { return a.Elems[0] }),
	"Array.reduceRight": reduceSeed(func(a *Array) Value { return a.Elems[len(a.Elems)-1] }),
}

// reduceSeed is the starting accumulator of reduce and reduceRight called
// without an initial value: the first (or last) element, or a trap on an
// empty array, as in JavaScript. The compiler-generated helper calls it; the
// callback loop itself is bytecode, since a native may not call back into
// the interpreter.
func reduceSeed(pick func(a *Array) Value) NativeFunc {
	return func(_ *Machine, args []Value) (Value, error) {
		a := asArr(args[0])
		if len(a.Elems) == 0 {
			return Null, typeError("reduce of an empty array with no initial value")
		}
		return pick(a), nil
	}
}

// arrFn adapts an array method: args[0] is the receiver.
func arrFn(f func(a *Array, rest []Value) Value) NativeFunc {
	return func(_ *Machine, args []Value) (Value, error) {
		return f(asArr(args[0]), args[1:]), nil
	}
}

func arrPop(a *Array, _ []Value) Value {
	n := len(a.Elems)
	if n == 0 {
		return Null
	}
	v := a.Elems[n-1]
	a.Elems[n-1] = Null // drop the reference for the collector
	a.Elems = a.Elems[:n-1]
	return v
}

func arrShift(a *Array, _ []Value) Value {
	if len(a.Elems) == 0 {
		return Null
	}
	v := a.Elems[0]
	a.Elems = append(a.Elems[:0], a.Elems[1:]...)
	return v
}

func arrUnshift(a *Array, rest []Value) Value {
	a.Elems = append(a.Elems, Null)
	copy(a.Elems[1:], a.Elems)
	a.Elems[0] = rest[0]
	return Num(float64(len(a.Elems)))
}

func arrAt(a *Array, rest []Value) Value {
	i := toInteger(asNum(rest[0]))
	if i < 0 {
		i += float64(len(a.Elems))
	}
	if i < 0 || i >= float64(len(a.Elems)) {
		return Null
	}
	return a.Elems[int(i)]
}

func arrSlice(a *Array, rest []Value) Value {
	n := len(a.Elems)
	from := relativeIndex(optNum(rest, 0, 0), n)
	to := relativeIndex(optNum(rest, 1, math.Inf(1)), n)
	if from >= to {
		return Ref(&Array{Elems: []Value{}})
	}
	return Ref(&Array{Elems: append([]Value{}, a.Elems[from:to]...)})
}

func arrConcat(a *Array, rest []Value) Value {
	other := asArr(rest[0])
	elems := make([]Value, 0, len(a.Elems)+len(other.Elems))
	return Ref(&Array{Elems: append(append(elems, a.Elems...), other.Elems...)})
}

func arrIndexOf(a *Array, rest []Value) Value {
	for i, e := range a.Elems {
		if strictEqual(e, rest[0]) {
			return Num(float64(i))
		}
	}
	return Num(-1)
}

func arrLastIndexOf(a *Array, rest []Value) Value {
	for i := len(a.Elems) - 1; i >= 0; i-- {
		if strictEqual(a.Elems[i], rest[0]) {
			return Num(float64(i))
		}
	}
	return Num(-1)
}

func arrIncludes(a *Array, rest []Value) Value {
	for _, e := range a.Elems {
		if sameValueZero(e, rest[0]) {
			return Bool(true)
		}
	}
	return Bool(false)
}

func arrJoin(a *Array, rest []Value) Value {
	sep := ","
	if len(rest) > 0 {
		sep = asStr(rest[0])
	}
	return Str(joinArray(a, sep, nil))
}

func arrReverse(a *Array, _ []Value) Value {
	for i, j := 0, len(a.Elems)-1; i < j; i, j = i+1, j-1 {
		a.Elems[i], a.Elems[j] = a.Elems[j], a.Elems[i]
	}
	return Ref(a)
}

func arrFill(a *Array, rest []Value) Value {
	for i := range a.Elems {
		a.Elems[i] = rest[0]
	}
	return Ref(a)
}

// arrSortNumbers sorts ascending with NaN last. The sort is stable, like JS.
func arrSortNumbers(a *Array, _ []Value) Value {
	sort.SliceStable(a.Elems, func(i, j int) bool {
		x, y := asNum(a.Elems[i]), asNum(a.Elems[j])
		return x < y || (!math.IsNaN(x) && math.IsNaN(y))
	})
	return Ref(a)
}

func arrSortStrings(a *Array, _ []Value) Value {
	sort.SliceStable(a.Elems, func(i, j int) bool {
		return LessUTF16(asStr(a.Elems[i]), asStr(a.Elems[j]))
	})
	return Ref(a)
}
