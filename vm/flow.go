package vm

// Promise.label (stage 21): names what a promise stands for, so the deadlock
// report can say "channel jobs (receive)" instead of "a promise created at".
func init() {
	register(map[string]NativeFunc{
		"Promise.label": func(m *Machine, a []Value) (Value, error) {
			asPromise(a[0]).label = asStr(a[1])
			return Null, nil
		},
	}, false)
}
