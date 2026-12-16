package vm

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"runtime"
	"strings"
	"syscall"
	"time"
)

// Natives that touch the machine (stage 13): process, fs, fs/promises and
// Date. Every one of them goes through m.host, so a test injects the clock,
// the environment and the permissions, and every file operation passes
// Host.CheckPath, the single choke point of the permission model.

func init() {
	register(map[string]NativeFunc{
		"Process.argv": func(m *Machine, _ []Value) (Value, error) {
			a := &Array{Elems: make([]Value, len(m.host.Args))}
			for i, s := range m.host.Args {
				a.Elems[i] = Str(s)
			}
			return Ref(a), nil
		},
		"Process.cwd":      func(m *Machine, _ []Value) (Value, error) { return Str(m.host.cwd()), nil },
		"Process.platform": func(_ *Machine, _ []Value) (Value, error) { return Str(platformName()), nil },
		"Process.env": func(m *Machine, a []Value) (Value, error) {
			name := asStr(a[0])
			if err := m.host.CheckEnv(name); err != nil {
				return Null, err
			}
			if v, ok := m.host.lookupEnv(name); ok {
				return Str(v), nil
			}
			return Null, nil
		},
		"Process.envKeys": func(m *Machine, _ []Value) (Value, error) {
			names := m.host.envNames()
			out := &Array{Elems: make([]Value, len(names))}
			for i, n := range names {
				out.Elems[i] = Str(n)
			}
			return Ref(out), nil
		},
		"Process.hasEnv": func(m *Machine, a []Value) (Value, error) {
			name := asStr(a[0])
			if err := m.host.CheckEnv(name); err != nil {
				return Null, err
			}
			_, ok := m.host.lookupEnv(name)
			return Bool(ok), nil
		},
		"Date.now":   func(m *Machine, _ []Value) (Value, error) { return Num(math.Floor(m.host.now())), nil },
		"Date.parse": func(_ *Machine, a []Value) (Value, error) { return Num(parseDate(asStr(a[0]))), nil },
		"Date.iso": func(_ *Machine, a []Value) (Value, error) {
			ms := asNum(a[0])
			if math.IsNaN(ms) {
				return Null, rangeError("Invalid time value")
			}
			return Str(time.UnixMilli(int64(ms)).UTC().Format("2006-01-02T15:04:05.000Z")), nil
		},
		"Date.part": datePart,
		"Date.make": dateMake,
	}, true)
	register(map[string]NativeFunc{
		"Process.exit": func(_ *Machine, a []Value) (Value, error) {
			return Null, &ExitError{Code: int(toInteger(asNum(a[0])))}
		},
		"Process.setEnv": func(m *Machine, a []Value) (Value, error) {
			name, v := asStr(a[0]), asStr(a[1])
			if err := m.host.CheckEnv(name); err != nil {
				return Null, err
			}
			if name == "" || strings.ContainsAny(name, "=\x00") || strings.ContainsRune(v, 0) {
				return Null, plainError(KindTypeError, "invalid environment variable name or value: %q", name)
			}
			m.host.writeEnv(name, &v)
			return Null, nil
		},
		"Process.deleteEnv": func(m *Machine, a []Value) (Value, error) {
			name := asStr(a[0])
			if err := m.host.CheckEnv(name); err != nil {
				return Null, err
			}
			m.host.writeEnv(name, nil)
			return Null, nil
		},
	}, false)
	for name, op := range fsOps {
		op := op
		register(map[string]NativeFunc{"Fs." + name: func(m *Machine, a []Value) (Value, error) {
			if err := m.host.CheckPath(op.write, asStr(a[0])); err != nil {
				return Null, err
			}
			v, err := op.do(m.host, asStr(a[0]), op.flagOf(a), op.data(a))
			if err != nil {
				return Null, fsError(err, op.syscall, asStr(a[0]))
			}
			return m.hostValue(v), nil
		}}, !op.void)
		register(map[string]NativeFunc{"FsP." + name: func(m *Machine, a []Value) (Value, error) {
			if err := m.host.CheckPath(op.write, asStr(a[0])); err != nil {
				return Null, err
			}
			host, path, flag, data := m.host, asStr(a[0]), op.flagOf(a), op.data(a)
			p, done := m.beginAsync()
			done.run(func() {
				v, err := op.do(host, path, flag, data)
				if err != nil {
					err = fsError(err, op.syscall, path)
				}
				done(v, err)
			})
			return Ref(p), nil
		}}, true)
	}
}

// flagOf reads the boolean argument of an operation that has one.
func (op fsOp) flagOf(a []Value) bool { return op.flag && asBool(a[1]) }

func platformName() string {
	if runtime.GOOS == "windows" {
		return "win32"
	}
	return runtime.GOOS
}

// fsOp is one file-system operation: do reads only immutable arguments
// (paths, flags) and the private data copy, and answers a plain Go value that
// hostValue converts, so it is safe on a host goroutine (it never touches the
// VM heap).
type fsOp struct {
	write, void bool
	// hasData marks an operation whose second argument is the bytes to
	// write: a string or a Uint8Array, copied to a []byte on the VM's turn
	// before any host goroutine sees it.
	hasData bool
	syscall string
	// flag marks an operation whose second argument is a boolean (mkdir
	// and rm: recursive). Every argument is decoded on the VM's turn, so the
	// host goroutine sees only Go values.
	flag bool
	do   func(h *Host, path string, flag bool, data []byte) (any, error)
}

var fsOps = map[string]fsOp{
	"readFile": {syscall: "open", do: func(h *Host, path string, flag bool, data []byte) (any, error) {
		b, err := os.ReadFile(h.resolvePath(path))
		return b, err
	}},
	"writeFile": {write: true, void: true, syscall: "open", hasData: true, do: func(h *Host, path string, flag bool, data []byte) (any, error) {
		return nil, os.WriteFile(h.resolvePath(path), data, 0o644)
	}},
	"appendFile": {write: true, void: true, syscall: "open", hasData: true, do: func(h *Host, path string, flag bool, data []byte) (any, error) {
		f, err := os.OpenFile(h.resolvePath(path), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			return nil, err
		}
		_, err = f.Write(data)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		return nil, err
	}},
	"exists": {syscall: "access", do: func(h *Host, path string, flag bool, data []byte) (any, error) {
		_, err := os.Stat(h.resolvePath(path))
		return err == nil, nil
	}},
	"mkdir": {write: true, void: true, flag: true, syscall: "mkdir", do: func(h *Host, path string, flag bool, data []byte) (any, error) {
		p := h.resolvePath(path)
		if flag {
			return nil, os.MkdirAll(p, 0o755)
		}
		return nil, os.Mkdir(p, 0o755)
	}},
	"readdir": {syscall: "scandir", do: func(h *Host, path string, flag bool, data []byte) (any, error) {
		ents, err := os.ReadDir(h.resolvePath(path))
		names := make([]string, len(ents))
		for i, e := range ents {
			names[i] = e.Name()
		}
		return names, err
	}},
	"rm": {write: true, void: true, flag: true, syscall: "rm", do: func(h *Host, path string, flag bool, data []byte) (any, error) {
		p := h.resolvePath(path)
		if flag {
			return nil, os.RemoveAll(p)
		}
		return nil, os.Remove(p)
	}},
	// stat answers [size, mtimeMs, isFile, isDirectory].
	"stat": {syscall: "stat", do: func(h *Host, path string, flag bool, data []byte) (any, error) {
		st, err := os.Stat(h.resolvePath(path))
		if err != nil {
			return nil, err
		}
		b := func(x bool) float64 {
			if x {
				return 1
			}
			return 0
		}
		return []float64{float64(st.Size()), float64(st.ModTime().UnixMilli()), b(st.Mode().IsRegular()), b(st.IsDir())}, nil
	}},
}

// data is the data operand as a private []byte, so the goroutine of an async
// operation never reads VM memory; nil for an operation without one.
func (op fsOp) data(a []Value) []byte {
	if !op.hasData {
		return nil
	}
	if s, ok := tryStr(a[1]); ok {
		return []byte(s)
	}
	return bytes.Clone(bytesOf(a[1]).B)
}

// fsError maps a Go error to the Node-style FsError: its code and the
// message `ENOENT: no such file or directory, open 'x'`.
func fsError(err error, call, path string) error {
	code, text := "EIO", "i/o error"
	switch {
	case errors.Is(err, fs.ErrNotExist):
		code, text = "ENOENT", "no such file or directory"
	case errors.Is(err, fs.ErrPermission):
		code, text = "EACCES", "permission denied"
	case errors.Is(err, fs.ErrExist):
		code, text = "EEXIST", "file already exists"
	case errors.Is(err, syscall.ENOTDIR):
		code, text = "ENOTDIR", "not a directory"
	case errors.Is(err, syscall.EISDIR):
		code, text = "EISDIR", "illegal operation on a directory"
	case errors.Is(err, syscall.ENOTEMPTY):
		code, text = "ENOTEMPTY", "directory not empty"
	}
	return &kindError{kind: "FsError", code: code, plain: true,
		msg: fmt.Sprintf("%s: %s, %s '%s'", code, text, call, path)}
}

// --- Date ---

// parseDate reads an ISO 8601 date or date-time, as Date.parse does for
// the formats TSX-VM supports; anything else is NaN (an invalid date).
func parseDate(s string) float64 {
	for _, layout := range []string{
		"2006-01-02T15:04:05.000Z07:00", "2006-01-02T15:04:05Z07:00", "2006-01-02T15:04Z07:00",
		"2006-01-02T15:04:05.000", "2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02", "2006-01", "2006",
	} {
		loc := time.UTC
		if strings.Contains(layout, "T") && !strings.Contains(layout, "Z07") {
			loc = time.Local // a date-time without an offset is local time, as in JS
		}
		if t, err := time.ParseInLocation(layout, s, loc); err == nil {
			return float64(t.UnixMilli())
		}
	}
	return math.NaN()
}

// datePart reads one component of a time value: 0 year, 1 month (0-11),
// 2 day, 3 hours, 4 minutes, 5 seconds, 6 milliseconds, 7 weekday, 8 the
// offset of local time from UTC in minutes (JS's sign: UTC minus local).
func datePart(_ *Machine, a []Value) (Value, error) {
	ms, part, local := asNum(a[0]), int(asNum(a[1])), asBool(a[2])
	if math.IsNaN(ms) {
		return Num(math.NaN()), nil
	}
	t := time.UnixMilli(int64(ms)).UTC()
	if local {
		t = t.In(time.Local)
	}
	switch part {
	case 0:
		return Num(float64(t.Year())), nil
	case 1:
		return Num(float64(t.Month() - 1)), nil
	case 2:
		return Num(float64(t.Day())), nil
	case 3:
		return Num(float64(t.Hour())), nil
	case 4:
		return Num(float64(t.Minute())), nil
	case 5:
		return Num(float64(t.Second())), nil
	case 6:
		return Num(float64(t.Nanosecond() / 1e6)), nil
	case 7:
		return Num(float64(t.Weekday())), nil
	}
	_, off := t.In(time.Local).Zone()
	return Num(float64(-off / 60)), nil
}

// dateMake builds a time value from components, with JS's overflow rules
// (month 12 is January of the next year; day 0 is the last of the month). A
// field far out of range gives NaN, as MakeDay/MakeTime and TimeClip do: the
// sum is checked in floats before any field becomes an int.
func dateMake(_ *Machine, a []Value) (Value, error) {
	var c [7]float64
	for i := range c {
		c[i] = toInteger(asNum(a[i]))
		if math.IsNaN(c[i]) || math.IsInf(c[i], 0) {
			return Num(math.NaN()), nil
		}
	}
	loc := time.UTC
	if asBool(a[7]) {
		loc = time.Local
	}
	ym := c[0] + math.Floor(c[1]/12)
	if math.Abs(ym) > 400000 {
		return Num(math.NaN()), nil
	}
	mn := int(c[1] - math.Floor(c[1]/12)*12)
	ms := c[3]*3.6e6 + c[4]*6e4 + c[5]*1e3 + c[6]
	days := float64(time.Date(int(ym), time.Month(mn+1), 1, 0, 0, 0, 0, time.UTC).Unix()/86400) + c[2] - 1
	if math.Abs(days*8.64e7+ms) > 8.64e15+1e9 {
		return Num(math.NaN()), nil
	}
	hh := math.Trunc(ms / 3.6e6)
	t := time.Date(int(ym), time.Month(mn+1), int(c[2]), int(hh), 0, 0, int(ms-hh*3.6e6)*1e6, loc)
	out := float64(t.UnixMilli())
	if math.Abs(out) > 8.64e15 {
		return Num(math.NaN()), nil
	}
	return Num(out), nil
}
