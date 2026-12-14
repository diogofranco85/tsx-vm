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
	"Array.join":        arrJoinNative,
	"Array.reverse":     arrFn(arrReverse),
	"Array.fill":        arrFn(arrFill),
	"Array.sortNumbers": arrFn(arrSortNumbers),
	"Array.sortStrings": arrFn(arrSortStrings),
	"Array.reduce":      reduceSeed(func(a *Array) Value { return a.At(0) }),
	"Array.reduceRight": reduceSeed(func(a *Array) Value { return a.At(a.Len() - 1) }),
}

// Every native below handles both forms of an Array: the compact nums of a
// number[] and the general Elems.

// reduceSeed is the starting accumulator of reduce and reduceRight called
// without an initial value: the first (or last) element, or a trap on an
// empty array, as in JavaScript. The compiler-generated helper calls it; the
// callback loop itself is bytecode, since a native may not call back into
// the interpreter.
func reduceSeed(pick func(a *Array) Value) NativeFunc {
	return func(_ *Machine, args []Value) (Value, error) {
		a := asArr(args[0])
		if a.Len() == 0 {
			return Null, typeError("reduce of an empty array with no initial value")
		}
		return pick(a), nil
	}
}

// arrFn adapts an array method: args[0] is the receiver.
func arrFn(f func(a *Array, rest []Value) (Value, error)) NativeFunc {
	return func(_ *Machine, args []Value) (Value, error) {
		return f(asArr(args[0]), args[1:])
	}
}

// numFor is v bound for a compact array; a non-number there is a checker
// hole or hand-written bytecode, so it traps as the array opcodes do.
func numFor(v Value) (float64, error) {
	x, ok := tryNum(v)
	if !ok {
		return 0, typeError("cannot store %s in a number[]", typeofNames[typeofKind(v)])
	}
	return x, nil
}

func arrPop(a *Array, _ []Value) (Value, error) {
	n := a.Len()
	if n == 0 {
		return Null, nil
	}
	if a.nums != nil {
		v := a.nums[n-1]
		a.nums = a.nums[:n-1]
		return Num(v), nil
	}
	v := a.Elems[n-1]
	a.Elems[n-1] = Null // drop the reference for the collector
	a.Elems = a.Elems[:n-1]
	return v, nil
}

func arrShift(a *Array, _ []Value) (Value, error) {
	if a.Len() == 0 {
		return Null, nil
	}
	v := a.At(0)
	if a.nums != nil {
		a.nums = append(a.nums[:0], a.nums[1:]...)
	} else {
		a.Elems = append(a.Elems[:0], a.Elems[1:]...)
	}
	return v, nil
}

func arrUnshift(a *Array, rest []Value) (Value, error) {
	if a.nums != nil {
		x, err := numFor(rest[0])
		if err != nil {
			return Null, err
		}
		a.nums = append(a.nums, 0)
		copy(a.nums[1:], a.nums)
		a.nums[0] = x
		return Num(float64(len(a.nums))), nil
	}
	a.Elems = append(a.Elems, Null)
	copy(a.Elems[1:], a.Elems)
	a.Elems[0] = rest[0]
	return Num(float64(len(a.Elems))), nil
}

func arrAt(a *Array, rest []Value) (Value, error) {
	n := float64(a.Len())
	i := toInteger(asNum(rest[0]))
	if i < 0 {
		i += n
	}
	if i < 0 || i >= n {
		return Null, nil
	}
	return a.At(int(i)), nil
}

func arrSlice(a *Array, rest []Value) (Value, error) {
	n := a.Len()
	from := relativeIndex(optNum(rest, 0, 0), n)
	to := relativeIndex(optNum(rest, 1, math.Inf(1)), n)
	if from >= to {
		from, to = 0, 0
	}
	if a.nums != nil {
		return Ref(&Array{nums: append([]float64{}, a.nums[from:to]...)}), nil
	}
	return Ref(&Array{Elems: append([]Value{}, a.Elems[from:to]...)}), nil
}

// arrConcat keeps the compact form when both sides have it; mixed forms
// give a general array.
func arrConcat(a *Array, rest []Value) (Value, error) {
	other := asArr(rest[0])
	if a.nums != nil && other.nums != nil {
		ns := make([]float64, 0, len(a.nums)+len(other.nums))
		return Ref(&Array{nums: append(append(ns, a.nums...), other.nums...)}), nil
	}
	elems := make([]Value, 0, a.Len()+other.Len())
	return Ref(&Array{Elems: append(append(elems, a.Slots()...), other.Slots()...)}), nil
}

// numIndex is the first (or, with last, the final) index of x in a compact
// array by ===: NaN is never found and -0 finds 0. A non-number is never
// strictly equal to a number, so it is not found either.
func numIndex(ns []float64, v Value, last bool) Value {
	x, ok := tryNum(v)
	if !ok {
		return Num(-1)
	}
	for k := range ns {
		i := k
		if last {
			i = len(ns) - 1 - k
		}
		if ns[i] == x {
			return Num(float64(i))
		}
	}
	return Num(-1)
}

func arrIndexOf(a *Array, rest []Value) (Value, error) {
	if a.nums != nil {
		return numIndex(a.nums, rest[0], false), nil
	}
	for i, e := range a.Elems {
		if strictEqual(e, rest[0]) {
			return Num(float64(i)), nil
		}
	}
	return Num(-1), nil
}

func arrLastIndexOf(a *Array, rest []Value) (Value, error) {
	if a.nums != nil {
		return numIndex(a.nums, rest[0], true), nil
	}
	for i := len(a.Elems) - 1; i >= 0; i-- {
		if strictEqual(a.Elems[i], rest[0]) {
			return Num(float64(i)), nil
		}
	}
	return Num(-1), nil
}

func arrIncludes(a *Array, rest []Value) (Value, error) {
	if a.nums != nil {
		y, ok := tryNum(rest[0])
		if !ok {
			return Bool(false), nil
		}
		for _, x := range a.nums {
			if x == y || (math.IsNaN(x) && math.IsNaN(y)) { // sameValueZero
				return Bool(true), nil
			}
		}
		return Bool(false), nil
	}
	for _, e := range a.Elems {
		if sameValueZero(e, rest[0]) {
			return Bool(true), nil
		}
	}
	return Bool(false), nil
}

// arrJoinNative stops building at what --max-memory leaves, not only at the
// string length limit.
func arrJoinNative(m *Machine, args []Value) (Value, error) {
	sep := ","
	if len(args) > 1 {
		sep = asStr(args[1])
	}
	limit, tooBig := maxStringUnits, errStringLength
	if m != nil && m.heap.limit > 0 {
		if room := max(m.heap.limit-m.heap.live, 0); room < limit {
			limit, tooBig = room, rangeError("out of memory")
		}
	}
	out, err := joinLimit(asArr(args[0]), sep, limit, tooBig)
	if err != nil {
		return Null, err
	}
	return Str(out), nil
}

func arrReverse(a *Array, _ []Value) (Value, error) {
	if a.nums != nil {
		for i, j := 0, len(a.nums)-1; i < j; i, j = i+1, j-1 {
			a.nums[i], a.nums[j] = a.nums[j], a.nums[i]
		}
	} else {
		for i, j := 0, len(a.Elems)-1; i < j; i, j = i+1, j-1 {
			a.Elems[i], a.Elems[j] = a.Elems[j], a.Elems[i]
		}
	}
	return Ref(a), nil
}

func arrFill(a *Array, rest []Value) (Value, error) {
	if a.nums != nil {
		x, err := numFor(rest[0])
		if err != nil {
			return Null, err
		}
		for i := range a.nums {
			a.nums[i] = x
		}
		return Ref(a), nil
	}
	for i := range a.Elems {
		a.Elems[i] = rest[0]
	}
	return Ref(a), nil
}

// numLess orders ascending with NaN last.
func numLess(x, y float64) bool { return x < y || (!math.IsNaN(x) && math.IsNaN(y)) }

// arrSortNumbers sorts ascending with NaN last. The sort is stable, like JS.
func arrSortNumbers(a *Array, _ []Value) (Value, error) {
	if a.nums != nil {
		sort.SliceStable(a.nums, func(i, j int) bool { return numLess(a.nums[i], a.nums[j]) })
		return Ref(a), nil
	}
	sort.SliceStable(a.Elems, func(i, j int) bool { return numLess(asNum(a.Elems[i]), asNum(a.Elems[j])) })
	return Ref(a), nil
}

// arrSortStrings sorts a string[], which is never compact.
func arrSortStrings(a *Array, _ []Value) (Value, error) {
	sort.SliceStable(a.Elems, func(i, j int) bool {
		return LessUTF16(asStr(a.Elems[i]), asStr(a.Elems[j]))
	})
	return Ref(a), nil
}
