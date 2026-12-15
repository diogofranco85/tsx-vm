package vm

// Fiber-local context (stage 19): the one slot the standard module "di"
// keeps a request scope in. It is a plain value: the VM never looks inside
// it, the collector treats it as a root while its fiber (or a timer armed by
// it) lives, and a fiber created from another starts with the same value.
// See spec/concurrency.md, "Fiber context".

func init() {
	register(map[string]NativeFunc{
		"Fiber.getContext": func(m *Machine, _ []Value) (Value, error) { return m.cur.ctx, nil },
	}, true)
	register(map[string]NativeFunc{
		"Fiber.setContext": func(m *Machine, a []Value) (Value, error) {
			m.cur.ctx = a[0]
			return Null, nil
		},
	}, false)
}
