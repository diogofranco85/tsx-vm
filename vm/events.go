package vm

func init() {
	register(map[string]NativeFunc{
		// Events.firstError is the first element of an emit's argument tuple
		// when it is an Error, else null: the "error" rule of tsv:events.
		"Events.firstError": func(_ *Machine, a []Value) (Value, error) {
			if arr, ok := tryArr(a[0]); ok && arr.Len() > 0 {
				if o, ok := tryObj(arr.At(0)); ok && isError(o.Shape) {
					return arr.At(0), nil
				}
			}
			return Null, nil
		},
	}, true)
}
