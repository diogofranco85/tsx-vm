package vm

import (
	"errors"
	"os"
	"strings"

	"github.com/diogofranco85/tsx-vm/vm/intl"
)

// Natives of tsv:intl (stdlib/modules/intl.tsv). The engine is vm/intl; this
// file only converts values. Locale data and the IANA time zone database are
// public host data, not files of the program, so none of this asks for a
// permission; the default locale and time zone come from the environment
// (LC_ALL, LC_MESSAGES, LANG and TZ) the way Deno's do, with no --allow-env.

func strsOf(v Value) []string {
	a := asArr(v)
	out := make([]string, a.Len())
	for i := range out {
		out[i] = asStr(a.At(i))
	}
	return out
}

func strArray(ss []string) Value {
	a := &Array{Elems: make([]Value, len(ss))}
	for i, s := range ss {
		a.Elems[i] = Str(s)
	}
	return Ref(a)
}

// intlErr turns an engine error into the Error class it names.
func intlErr(err error) error {
	var e *intl.Error
	if errors.As(err, &e) {
		return plainError(e.Type, "%s", e.Msg)
	}
	return err
}

// intlLocale is the default locale: LC_ALL, LC_MESSAGES, LANG as "pt_BR.UTF-8".
func (h *Host) intlLocale() string {
	for _, k := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		v, ok := h.lookupEnv(k)
		if !ok || v == "" || v == "C" || v == "POSIX" {
			continue
		}
		v, _, _ = strings.Cut(v, ".")
		v, _, _ = strings.Cut(v, "@")
		return strings.ReplaceAll(v, "_", "-")
	}
	return "en-US"
}

// intlZone is the default time zone: TZ, else the zone /etc/localtime links
// to, else UTC.
func (h *Host) intlZone() string {
	if v, ok := h.lookupEnv("TZ"); ok && v != "" {
		v = strings.TrimPrefix(v, ":")
		if name, ok := intl.ValidTimeZone(v); ok {
			return name
		}
	}
	if p, err := os.Readlink("/etc/localtime"); err == nil {
		if _, after, ok := strings.Cut(p, "zoneinfo/"); ok {
			if name, ok := intl.ValidTimeZone(after); ok {
				return name
			}
		}
	}
	return "UTC"
}

func init() {
	register(map[string]NativeFunc{
		"Intl.defaults": func(m *Machine, _ []Value) (Value, error) {
			return strArray([]string{m.host.intlLocale(), m.host.intlZone()}), nil
		},
		"Intl.canonical": func(_ *Machine, a []Value) (Value, error) {
			out, err := intl.Canonicalize(strsOf(a[0]))
			if err != nil {
				return Null, intlErr(err)
			}
			return strArray(out), nil
		},
		"Intl.supported": func(_ *Machine, a []Value) (Value, error) {
			out, err := intl.Supported(strsOf(a[0]))
			if err != nil {
				return Null, intlErr(err)
			}
			return strArray(out), nil
		},
		"Intl.options": func(_ *Machine, a []Value) (Value, error) { return strArray(intl.Options(asStr(a[0]))), nil },
		"Intl.supportedValuesOf": func(_ *Machine, a []Value) (Value, error) {
			out, err := intl.SupportedValues(asStr(a[0]))
			if err != nil {
				return Null, intlErr(err)
			}
			return strArray(out), nil
		},
		"Intl.localeParts": func(_ *Machine, a []Value) (Value, error) {
			out, err := intl.LocaleParts(asStr(a[0]))
			if err != nil {
				return Null, intlErr(err)
			}
			return strArray(out), nil
		},
		"Intl.localeInfo": func(_ *Machine, a []Value) (Value, error) {
			out, err := intl.LocaleInfo(asStr(a[0]), asStr(a[1]))
			if err != nil {
				return Null, intlErr(err)
			}
			return strArray(out), nil
		},
		"Intl.localeBuild": func(_ *Machine, a []Value) (Value, error) {
			out, err := intl.LocaleBuild(strsOf(a[0]))
			if err != nil {
				return Null, intlErr(err)
			}
			return Str(out), nil
		},
		"Intl.localeMaximize": func(_ *Machine, a []Value) (Value, error) {
			out, err := intl.Maximize(asStr(a[0]))
			return Str(out), intlErr(err)
		},
		"Intl.localeMinimize": func(_ *Machine, a []Value) (Value, error) {
			out, err := intl.Minimize(asStr(a[0]))
			return Str(out), intlErr(err)
		},
		"Intl.toLocaleCase": func(_ *Machine, a []Value) (Value, error) {
			out, err := intl.ToLocaleCase(asStr(a[0]), asStr(a[1]), asBool(a[2]))
			return Str(out), intlErr(err)
		},
		"Intl.nfResolve": func(m *Machine, a []Value) (Value, error) {
			out, err := intl.ResolveNumberFormat(strsOf(a[0]), strsOf(a[1]), m.host.intlLocale())
			return Str(out), intlErr(err)
		},
		"Intl.nfFormat": func(_ *Machine, a []Value) (Value, error) {
			return strArray(intl.NumberFormat(asStr(a[0]), asNum(a[1]), nil, asBool(a[2]))), nil
		},
		"Intl.nfFormatBig": func(_ *Machine, a []Value) (Value, error) {
			return strArray(intl.NumberFormat(asStr(a[0]), 0, asBig(a[1]), asBool(a[2]))), nil
		},
		"Intl.dtfResolve": func(m *Machine, a []Value) (Value, error) {
			out, err := intl.ResolveDateTimeFormat(strsOf(a[0]), strsOf(a[1]), m.host.intlLocale(), m.host.intlZone(), asStr(a[2]), asStr(a[3]))
			return Str(out), intlErr(err)
		},
		"Intl.dtfFormat": func(_ *Machine, a []Value) (Value, error) {
			out, err := intl.DateFormat(asStr(a[0]), asNum(a[1]), asBool(a[2]))
			if err != nil {
				return Null, intlErr(err)
			}
			return strArray(out), nil
		},
		"Intl.dtfRange": func(_ *Machine, a []Value) (Value, error) {
			out, err := intl.DateFormatRange(asStr(a[0]), asNum(a[1]), asNum(a[2]))
			if err != nil {
				return Null, intlErr(err)
			}
			return strArray(out), nil
		},
		"Intl.colResolve": func(m *Machine, a []Value) (Value, error) {
			out, err := intl.ResolveCollator(strsOf(a[0]), strsOf(a[1]), m.host.intlLocale())
			return Str(out), intlErr(err)
		},
		"Intl.colCompare": func(_ *Machine, a []Value) (Value, error) {
			return Num(float64(intl.Compare(asStr(a[0]), asStr(a[1]), asStr(a[2])))), nil
		},
		"Intl.prResolve": func(m *Machine, a []Value) (Value, error) {
			out, err := intl.ResolvePluralRules(strsOf(a[0]), strsOf(a[1]), m.host.intlLocale())
			return Str(out), intlErr(err)
		},
		"Intl.prSelect": func(_ *Machine, a []Value) (Value, error) {
			return Str(intl.PluralSelect(asStr(a[0]), asNum(a[1]))), nil
		},
		"Intl.rtfResolve": func(m *Machine, a []Value) (Value, error) {
			out, err := intl.ResolveRelativeTimeFormat(strsOf(a[0]), strsOf(a[1]), m.host.intlLocale())
			return Str(out), intlErr(err)
		},
		"Intl.rtfFormat": func(_ *Machine, a []Value) (Value, error) {
			out, err := intl.RelativeTime(asStr(a[0]), asNum(a[1]), asStr(a[2]), asBool(a[3]))
			if err != nil {
				return Null, intlErr(err)
			}
			return strArray(out), nil
		},
		"Intl.listResolve": func(m *Machine, a []Value) (Value, error) {
			out, err := intl.ResolveListFormat(strsOf(a[0]), strsOf(a[1]), m.host.intlLocale())
			return Str(out), intlErr(err)
		},
		"Intl.listFormat": func(_ *Machine, a []Value) (Value, error) {
			return strArray(intl.List(asStr(a[0]), strsOf(a[1]), asBool(a[2]))), nil
		},
		"Intl.dnResolve": func(m *Machine, a []Value) (Value, error) {
			out, err := intl.ResolveDisplayNames(strsOf(a[0]), strsOf(a[1]), m.host.intlLocale())
			return Str(out), intlErr(err)
		},
		"Intl.dnOf": func(_ *Machine, a []Value) (Value, error) {
			name, ok, err := intl.DisplayName(asStr(a[0]), asStr(a[1]))
			if err != nil {
				return Null, intlErr(err)
			}
			if !ok {
				return Null, nil
			}
			return Str(name), nil
		},
		"Intl.segResolve": func(m *Machine, a []Value) (Value, error) {
			out, err := intl.ResolveSegmenter(strsOf(a[0]), strsOf(a[1]), m.host.intlLocale())
			return Str(out), intlErr(err)
		},
		"Intl.segment": func(_ *Machine, a []Value) (Value, error) {
			return strArray(intl.Segment(asStr(a[0]), asStr(a[1]))), nil
		},
	}, true)
}
