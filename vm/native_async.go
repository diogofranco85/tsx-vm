package vm

// Natives of the standard library's timers and promises (stdlib/promise.tsv).
// They only register or flip state; none calls back into the interpreter.

func init() {
	register(map[string]NativeFunc{
		"Timer.add": func(m *Machine, args []Value) (Value, error) {
			cb := asClosure(args[0])
			if cb.Fn.ParamCount != 0 {
				return Null, typeError("a timer callback takes no arguments")
			}
			return Num(float64(m.addTimer(cb, asNum(args[1]), asBool(args[2])))), nil
		},
	}, true)
	register(map[string]NativeFunc{
		"Timer.clear": func(m *Machine, args []Value) (Value, error) {
			m.clearTimer(int(asNum(args[0])))
			return Null, nil
		},
	}, false)
}

func init() {
	register(map[string]NativeFunc{
		"Promise.failed": func(m *Machine, args []Value) (Value, error) {
			return Bool(asPromise(args[0]).state == promiseRejected), nil
		},
		"Promise.reason": func(m *Machine, args []Value) (Value, error) {
			return asPromise(args[0]).value, nil
		},
		"Promise.value": func(m *Machine, args []Value) (Value, error) {
			return asPromise(args[0]).value, nil
		},
	}, true)
	register(map[string]NativeFunc{
		// forward settles out with the outcome of the settled promise p.
		"Promise.forward": func(m *Machine, args []Value) (Value, error) {
			out, p := asPromise(args[0]), asPromise(args[1])
			if p.state == promiseRejected {
				m.reject(out, p.value)
			} else {
				m.resolve(out, p.value)
			}
			return Null, nil
		},
	}, false)
}
