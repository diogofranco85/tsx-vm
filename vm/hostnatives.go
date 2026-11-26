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
				a.Elems[i] = s
			}
			return a, nil
		},
		"Process.cwd":      func(m *Machine, _ []Value) (Value, error) { return m.host.cwd(), nil },
		"Process.platform": func(_ *Machine, _ []Value) (Value, error) { return platformName(), nil },
		"Process.env": func(m *Machine, a []Value) (Value, error) {
			name := a[0].(string)
			if err := m.host.CheckEnv(name); err != nil {
				return nil, err
			}
			if v, ok := m.host.lookupEnv(name); ok {
				return v, nil
			}
			return nil, nil
		},
		"Process.hasEnv": func(m *Machine, a []Value) (Value, error) {
			name := a[0].(string)
			if err := m.host.CheckEnv(name); err != nil {
				return nil, err
			}
			_, ok := m.host.lookupEnv(name)
			return ok, nil
		},
		"Date.now":   func(m *Machine, _ []Value) (Value, error) { return math.Floor(m.host.now()), nil },
		"Date.parse": func(_ *Machine, a []Value) (Value, error) { return parseDate(a[0].(string)), nil },
		"Date.iso": func(_ *Machine, a []Value) (Value, error) {
			ms := a[0].(float64)
			if math.IsNaN(ms) {
				return nil, rangeError("Invalid time value")
			}
			return time.UnixMilli(int64(ms)).UTC().Format("2006-01-02T15:04:05.000Z"), nil
		},
		"Date.part": datePart,
		"Date.make": dateMake,
	}, true)
	register(map[string]NativeFunc{
		"Process.exit": func(_ *Machine, a []Value) (Value, error) {
			return nil, &ExitError{Code: int(toInteger(a[0].(float64)))}
		},
		"Process.setEnv": func(m *Machine, a []Value) (Value, error) {
			name, v := a[0].(string), a[1].(string)
			if err := m.host.CheckEnv(name); err != nil {
				return nil, err
			}
			if name == "" || strings.ContainsAny(name, "=\x00") || strings.ContainsRune(v, 0) {
				return nil, plainError(KindTypeError, "invalid environment variable name or value: %q", name)
			}
			m.host.writeEnv(name, &v)
			return nil, nil
		},
		"Process.deleteEnv": func(m *Machine, a []Value) (Value, error) {
			name := a[0].(string)
			if err := m.host.CheckEnv(name); err != nil {
				return nil, err
			}
			m.host.writeEnv(name, nil)
			return nil, nil
		},
	}, false)
	for name, op := range fsOps {
		op := op
		register(map[string]NativeFunc{"Fs." + name: func(m *Machine, a []Value) (Value, error) {
			if err := m.host.CheckPath(op.write, a[0].(string)); err != nil {
				return nil, err
			}
			a = op.args(a)
			v, err := op.do(m.host, a)
			if err != nil {
				return nil, fsError(err, op.syscall, a[0].(string))
			}
			return m.hostValue(v), nil
		}}, !op.void)
		register(map[string]NativeFunc{"FsP." + name: func(m *Machine, a []Value) (Value, error) {
			if err := m.host.CheckPath(op.write, a[0].(string)); err != nil {
				return nil, err
			}
			a = op.args(a)
			p, done := m.beginAsync()
			host, path := m.host, a[0].(string)
			go func() {
				v, err := op.do(host, a)
				if err != nil {
					err = fsError(err, op.syscall, path)
				}
				done(v, err)
			}()
			return p, nil
		}}, true)
	}
}

func platformName() string {
	if runtime.GOOS == "windows" {
		return "win32"
	}
	return runtime.GOOS
}

// fsOp is one file-system operation: do runs on plain Go values, so it is
// safe on a host goroutine (it never touches the VM heap).
type fsOp struct {
	write, void bool
	// data marks an operation whose second argument is the bytes to write: a
	// string or a Uint8Array, copied to a []byte on the VM's turn before any
	// host goroutine sees it.
	data    bool
	syscall string
	do      func(h *Host, a []Value) (Value, error)
}

var fsOps = map[string]fsOp{
	"readFile": {syscall: "open", do: func(h *Host, a []Value) (Value, error) {
		b, err := os.ReadFile(h.resolvePath(a[0].(string)))
		return b, err
	}},
	"writeFile": {write: true, void: true, syscall: "open", data: true, do: func(h *Host, a []Value) (Value, error) {
		return nil, os.WriteFile(h.resolvePath(a[0].(string)), a[1].([]byte), 0o644)
	}},
	"appendFile": {write: true, void: true, syscall: "open", data: true, do: func(h *Host, a []Value) (Value, error) {
		f, err := os.OpenFile(h.resolvePath(a[0].(string)), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			return nil, err
		}
		_, err = f.Write(a[1].([]byte))
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		return nil, err
	}},
	"exists": {syscall: "access", do: func(h *Host, a []Value) (Value, error) {
		_, err := os.Stat(h.resolvePath(a[0].(string)))
		return err == nil, nil
	}},
	"mkdir": {write: true, void: true, syscall: "mkdir", do: func(h *Host, a []Value) (Value, error) {
		p := h.resolvePath(a[0].(string))
		if a[1].(bool) {
			return nil, os.MkdirAll(p, 0o755)
		}
		return nil, os.Mkdir(p, 0o755)
	}},
	"readdir": {syscall: "scandir", do: func(h *Host, a []Value) (Value, error) {
		ents, err := os.ReadDir(h.resolvePath(a[0].(string)))
		names := make([]string, len(ents))
		for i, e := range ents {
			names[i] = e.Name()
		}
		return names, err
	}},
	"rm": {write: true, void: true, syscall: "rm", do: func(h *Host, a []Value) (Value, error) {
		p := h.resolvePath(a[0].(string))
		if a[1].(bool) {
			return nil, os.RemoveAll(p)
		}
		return nil, os.Remove(p)
	}},
	// stat answers [size, mtimeMs, isFile, isDirectory].
	"stat": {syscall: "stat", do: func(h *Host, a []Value) (Value, error) {
		st, err := os.Stat(h.resolvePath(a[0].(string)))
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

// args is the argument list with the data operand turned into a private
// []byte, so the goroutine of an async operation never reads VM memory.
func (op fsOp) args(a []Value) []Value {
	if !op.data {
		return a
	}
	out := append([]Value(nil), a...)
	switch d := a[1].(type) {
	case string:
		out[1] = []byte(d)
	default:
		out[1] = bytes.Clone(bytesOf(d).B)
	}
	return out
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
	ms, part, local := a[0].(float64), int(a[1].(float64)), a[2].(bool)
	if math.IsNaN(ms) {
		return math.NaN(), nil
	}
	t := time.UnixMilli(int64(ms)).UTC()
	if local {
		t = t.In(time.Local)
	}
	switch part {
	case 0:
		return float64(t.Year()), nil
	case 1:
		return float64(t.Month() - 1), nil
	case 2:
		return float64(t.Day()), nil
	case 3:
		return float64(t.Hour()), nil
	case 4:
		return float64(t.Minute()), nil
	case 5:
		return float64(t.Second()), nil
	case 6:
		return float64(t.Nanosecond() / 1e6), nil
	case 7:
		return float64(t.Weekday()), nil
	}
	_, off := t.In(time.Local).Zone()
	return float64(-off / 60), nil
}

// dateMake builds a time value from components, with JS's overflow rules
// (month 12 is January of the next year; day 0 is the last of the month).
func dateMake(_ *Machine, a []Value) (Value, error) {
	var c [7]float64
	for i := range c {
		c[i] = a[i].(float64)
		if math.IsNaN(c[i]) || math.IsInf(c[i], 0) {
			return math.NaN(), nil
		}
	}
	loc := time.UTC
	if a[7].(bool) {
		loc = time.Local
	}
	t := time.Date(int(c[0]), time.Month(int(c[1])+1), int(c[2]), int(c[3]), int(c[4]), int(c[5]),
		int(c[6])*1e6, loc)
	ms := float64(t.UnixMilli())
	if math.Abs(ms) > 8.64e15 {
		return math.NaN(), nil
	}
	return ms, nil
}
