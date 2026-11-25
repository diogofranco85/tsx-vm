package vm

// Natives of the standard library's timers and promises (stdlib/promise.tsv).
// They only register or flip state; none calls back into the interpreter.

func init() {
	register(map[string]NativeFunc{
		"Timer.add": func(m *Machine, args []Value) (Value, error) {
			cb := args[0].(*Closure)
			if cb.Fn.ParamCount != 0 {
				return nil, typeError("a timer callback takes no arguments")
			}
			return float64(m.addTimer(cb, args[1].(float64), args[2].(bool))), nil
		},
	}, true)
	register(map[string]NativeFunc{
		"Timer.clear": func(m *Machine, args []Value) (Value, error) {
			m.clearTimer(int(args[0].(float64)))
			return nil, nil
		},
	}, false)
}

func init() {
	register(map[string]NativeFunc{
		"Promise.failed": func(m *Machine, args []Value) (Value, error) {
			return args[0].(*Promise).state == promiseRejected, nil
		},
		"Promise.reason": func(m *Machine, args []Value) (Value, error) {
			return args[0].(*Promise).value, nil
		},
		"Promise.value": func(m *Machine, args []Value) (Value, error) {
			return args[0].(*Promise).value, nil
		},
	}, true)
	register(map[string]NativeFunc{
		// forward settles out with the outcome of the settled promise p.
		"Promise.forward": func(m *Machine, args []Value) (Value, error) {
			out, p := args[0].(*Promise), args[1].(*Promise)
			if p.state == promiseRejected {
				m.reject(out, p.value)
			} else {
				m.resolve(out, p.value)
			}
			return nil, nil
		},
	}, false)
}
