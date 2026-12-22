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
	register(map[string]NativeFunc{
		"Fiber.localGet": func(m *Machine, a []Value) (Value, error) {
			if v, ok := m.cur.locals[asStr(a[0])]; ok {
				return v, nil
			}
			return Null, nil
		},
	}, true)
	register(map[string]NativeFunc{
		"Fiber.localSet": func(m *Machine, a []Value) (Value, error) {
			next := make(map[string]Value, len(m.cur.locals)+1)
			for k, v := range m.cur.locals {
				next[k] = v
			}
			next[asStr(a[0])] = a[1]
			m.cur.locals = next
			return Null, nil
		},
		"Fiber.localRestore": func(m *Machine, a []Value) (Value, error) {
			key := asStr(a[0])
			next := make(map[string]Value, len(m.cur.locals))
			for k, v := range m.cur.locals {
				if k != key {
					next[k] = v
				}
			}
			if !isNull(a[1]) {
				next[key] = a[1]
			}
			m.cur.locals = next
			return Null, nil
		},
	}, false)
}
