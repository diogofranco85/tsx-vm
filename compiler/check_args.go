package compiler

// Named arguments (stage 20): `f(x, y: 2)`. A call that names arguments is
// rewritten into a positional one before anything else looks at it, so the
// bytecode never sees a name. Omitted optional and default parameters are
// filled in by padOptional afterwards.

// firstNamed is the index of the first named argument.
func firstNamed(names []string) int {
	for i, n := range names {
		if n != "" {
			return i
		}
	}
	return 0
}

// reorder rewrites a call with named arguments against the callee's
// parameters (receiver excluded).
func (c *checker) reorder(call *Call, params []Param, name string) error {
	args, err := c.reorderArgs(call.Pos, call.Args, call.Names, call.NamePos, params, "function "+strQuote(name))
	if err != nil {
		return err
	}
	call.Args, call.Names, call.NamePos = args, nil, nil
	return nil
}

func (c *checker) reorderArgs(at Pos, args []Expr, names []string, namePos []Pos, params []Param, callee string) ([]Expr, error) {
	if names == nil {
		return args, nil
	}
	slots := make([]Expr, len(params))
	last, seenNamed := -1, false
	var order []Expr // the arguments in source order
	for i, arg := range args {
		if names[i] == "" {
			if seenNamed {
				return nil, c.errAt(arg.Position(), "a positional argument cannot follow a named one")
			}
			if i >= len(params) {
				return nil, c.errAt(at, "%s expects at most %d argument(s), found %d", callee, len(params), len(args))
			}
			slots[i], last = arg, i
			order = append(order, arg)
			continue
		}
		seenNamed = true
		idx := -1
		for j, p := range params {
			if p.Name == names[i] && !p.Rest {
				idx = j
			}
		}
		switch {
		case idx < 0:
			return nil, c.errAt(namePos[i], "%s has no parameter named %q", callee, names[i])
		case slots[idx] != nil:
			return nil, c.errAt(namePos[i], "the argument %q is given twice", names[i])
		}
		slots[idx] = arg
		order = append(order, arg)
		if idx > last {
			last = idx
		}
	}
	out := make([]Expr, last+1)
	for i := range out {
		switch {
		case slots[i] != nil:
			out[i] = slots[i]
		case params[i].Optional:
			out[i] = defaultOf(params[i], at)
		default:
			return nil, c.errAt(at, "%s needs the argument %q", callee, params[i].Name)
		}
	}
	// JS evaluates arguments left to right: when source order differs from
	// parameter order, codegen (gen.args) evaluates in this order into
	// temporaries, keyed by the first argument.
	for i := 1; i < len(order); i++ {
		if argIndex(out, order[i]) < argIndex(out, order[i-1]) {
			c.info.ArgOrder[out[0]] = order
			break
		}
	}
	return out, nil
}

func argIndex(xs []Expr, e Expr) int {
	for i, x := range xs {
		if x == e {
			return i
		}
	}
	return -1
}
