package vm

import (
	"math"
	"strings"
	"time"
)

// Natives of the standard module "test" (stdlib/modules/test.tsv). They never
// call back into the interpreter: assertions run in TSX-VM, these only
// compare, print and report.

func init() {
	register(map[string]NativeFunc{
		"Test.same":  func(_ *Machine, a []Value) (Value, error) { return Bool(sameValue(a[0], a[1])), nil },
		"Test.equal": func(_ *Machine, a []Value) (Value, error) { return Bool(DeepEqual(a[0], a[1], asBool(a[2]))), nil },
		"Test.show":  func(_ *Machine, a []Value) (Value, error) { return Str(Pretty(a[0], asBool(a[1]))), nil },
		"Test.compare": func(_ *Machine, a []Value) (Value, error) {
			return Num(compareValues(a[0], a[1])), nil
		},
		"Test.contains": func(_ *Machine, a []Value) (Value, error) {
			if s, ok := tryStr(a[0]); ok {
				t, isStr := tryStr(a[1])
				return Bool(isStr && strings.Contains(s, t)), nil
			}
			xs, ok := tryArr(a[0])
			if !ok {
				return Bool(false), nil
			}
			for i := 0; i < xs.Len(); i++ {
				if sameValueZero(xs.At(i), a[1]) {
					return Bool(true), nil
				}
			}
			return Bool(false), nil
		},
		"Test.length": func(_ *Machine, a []Value) (Value, error) {
			if s, ok := tryStr(a[0]); ok {
				return Num(float64(newUstr(s).len())), nil
			}
			return Num(float64(asArr(a[0]).Len())), nil
		},
		"Test.isA": func(_ *Machine, a []Value) (Value, error) {
			o, ok := tryObj(a[0])
			return Bool(ok && o.Shape.isA(int(asNum(a[1])))), nil
		},
		"Test.close": func(_ *Machine, a []Value) (Value, error) {
			x, y := asNum(a[0]), asNum(a[1])
			if x == y {
				return Bool(true), nil
			}
			return Bool(math.Abs(x-y) < math.Pow(10, -asNum(a[2]))/2), nil
		},
		"Test.wall": func(_ *Machine, _ []Value) (Value, error) {
			return Num(float64(time.Now().UnixNano()) / 1e6), nil
		},
		"Test.args": func(m *Machine, _ []Value) (Value, error) {
			return strings2(m.testHost().Args), nil
		},
		"Test.faults": func(m *Machine, a []Value) (Value, error) {
			h := m.testHost()
			if h.Faults == nil {
				return strings2(nil), nil
			}
			return strings2(h.Faults(int(asNum(a[0])))), nil
		},
		"Test.spawn": func(m *Machine, a []Value) (Value, error) {
			c := asClosure(a[0])
			if c.Fn.ParamCount != 0 {
				return Null, typeError("a test body takes no parameters")
			}
			p := m.newPromise()
			m.enqueue(job{kind: jobStart, fiber: m.startFiber(c, nil, p)})
			return Ref(p), nil
		},
	}, true)
	register(map[string]NativeFunc{
		"Test.event": func(m *Machine, a []Value) (Value, error) {
			arr := asArr(a[0])
			fields := make([]string, arr.Len())
			for i := range fields {
				fields[i] = asStr(arr.At(i))
			}
			m.testHost().Event(fields)
			return Null, nil
		},
		// Test.exit ends the program once the runner has reported everything:
		// a test may leave timers behind that would keep the loop alive.
		"Test.exit": func(_ *Machine, _ []Value) (Value, error) { return Null, &ExitError{} },
	}, false)
}

func strings2(ss []string) Value {
	a := &Array{Elems: make([]Value, len(ss))}
	for i, s := range ss {
		a.Elems[i] = Str(s)
	}
	return Ref(a)
}

// testHost is the host's TestHost, or an inert one for a program not run by
// `tsv test`, so the natives never dereference nil.
func (m *Machine) testHost() *TestHost {
	if m.host.Test == nil {
		m.host.Test = &TestHost{Event: func([]string) {}}
	}
	return m.host.Test
}

// compareValues orders two numbers, two bigints or two strings: -1, 0, 1,
// and NaN when a number is NaN or the kinds differ.
func compareValues(a, b Value) float64 {
	if x, ok := numeric(a); ok {
		if y, ok := numeric(b); ok {
			switch {
			case math.IsNaN(x) || math.IsNaN(y):
				return math.NaN()
			case x < y:
				return -1
			case x > y:
				return 1
			}
			return 0
		}
	}
	if kindOf(a) == KindBigint && kindOf(b) == KindBigint {
		return float64(asBig(a).Cmp(asBig(b)))
	}
	if kindOf(a) == KindString && kindOf(b) == KindString {
		return float64(strings.Compare(asStr(a), asStr(b)))
	}
	return math.NaN()
}

func init() {
	register(map[string]NativeFunc{
		"Test.inspect": func(_ *Machine, a []Value) (Value, error) { return Str(Inspect(a[0])), nil },
	}, true)
}

func init() {
	register(map[string]NativeFunc{
		"Test.typeName": func(m *Machine, a []Value) (Value, error) {
			n := int(asNum(a[0]))
			if n < 1 || n >= len(m.prog.Types) {
				return Str("?"), nil
			}
			return Str(m.prog.Types[n].Name), nil
		},
	}, true)
}

func init() {
	register(map[string]NativeFunc{
		// Test.spawn runs a function of no parameters, sync or async, in a
		// fiber of its own and returns the promise of its outcome. The fiber
		// starts with the context of its creator, so DI scopes never leak
		// from one test into the next.
		// Test.tag marks the running fiber, and so everything it starts, as
		// belonging to test n-1 (0 for none), to blame a late fault on it.
		"Test.tag": func(m *Machine, a []Value) (Value, error) {
			m.cur.tag = int(asNum(a[0]))
			return Null, nil
		},
	}, false)
}
