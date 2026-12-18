package vm

import (
	"math"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// String.fromCharCode, String.fromCodePoint and the URI functions of JS.
//
// ponytail: a Go string cannot hold a lone surrogate, so fromCharCode turns
// one into U+FFFD (see ustr). Pairs combine as in JS.

func uriError() error { return &kindError{kind: KindURIError, msg: "URI malformed", plain: true} }

func strFromCharCode(_ *Machine, a []Value) (Value, error) {
	units := make([]uint16, len(a))
	for i, v := range a {
		units[i] = uint16(int64(toInteger(asNum(v)))) // modulo 2^16, as ToUint16
	}
	return Str(string(utf16.Decode(units))), nil
}

func strFromCodePoint(_ *Machine, a []Value) (Value, error) {
	var b strings.Builder
	for _, v := range a {
		x := asNum(v)
		if x != math.Trunc(x) || x < 0 || x > 0x10FFFF {
			return Null, &kindError{kind: KindRangeError, msg: "Invalid code point " + FormatNumber(x), plain: true}
		}
		b.WriteRune(rune(x)) // a surrogate becomes U+FFFD
	}
	return Str(b.String()), nil
}

const (
	uriUnreserved = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_.!~*'()"
	uriReserved   = ";/?:@&=+$,#"
)

func uriEncode(keep string) NativeFunc {
	return func(_ *Machine, a []Value) (Value, error) {
		s := asStr(a[0])
		var b strings.Builder
		for i := 0; i < len(s); i++ {
			c := s[i]
			if strings.IndexByte(keep, c) >= 0 {
				b.WriteByte(c)
				continue
			}
			b.WriteByte('%')
			b.WriteByte("0123456789ABCDEF"[c>>4])
			b.WriteByte("0123456789ABCDEF"[c&15])
		}
		return Str(b.String()), nil
	}
}

func hexVal(c byte) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'a' && c <= 'f':
		return int(c-'a') + 10
	case c >= 'A' && c <= 'F':
		return int(c-'A') + 10
	}
	return -1
}

// uriDecode decodes %XX runs; a sequence that decodes to a character of
// preserve stays escaped (decodeURI keeps the reserved set).
func uriDecode(preserve string) NativeFunc {
	return func(_ *Machine, a []Value) (Value, error) {
		s := asStr(a[0])
		var b strings.Builder
		for i := 0; i < len(s); {
			if s[i] != '%' {
				b.WriteByte(s[i])
				i++
				continue
			}
			start := i
			first, ok := pctByte(s, i)
			if !ok {
				return Null, uriError()
			}
			i += 3
			if first < 0x80 {
				if strings.IndexByte(preserve, first) >= 0 {
					b.WriteString(s[start:i])
				} else {
					b.WriteByte(first)
				}
				continue
			}
			n := 0
			switch {
			case first&0xE0 == 0xC0:
				n = 2
			case first&0xF0 == 0xE0:
				n = 3
			case first&0xF8 == 0xF0:
				n = 4
			default:
				return Null, uriError()
			}
			buf := []byte{first}
			for k := 1; k < n; k++ {
				c, ok := pctByte(s, i)
				if !ok || c&0xC0 != 0x80 {
					return Null, uriError()
				}
				buf = append(buf, c)
				i += 3
			}
			if r, size := utf8.DecodeRune(buf); r == utf8.RuneError || size != n {
				return Null, uriError()
			}
			b.Write(buf)
		}
		return Str(b.String()), nil
	}
}

func pctByte(s string, i int) (byte, bool) {
	if i+2 >= len(s) || s[i] != '%' {
		return 0, false
	}
	h, l := hexVal(s[i+1]), hexVal(s[i+2])
	if h < 0 || l < 0 {
		return 0, false
	}
	return byte(h<<4 | l), true
}

// spreadOf adapts a variadic number native to one number[] argument
// (`String.fromCharCode(...codes)`).
func spreadOf(f NativeFunc) NativeFunc {
	return func(m *Machine, a []Value) (Value, error) {
		arr := asArr(a[0])
		xs := make([]Value, arr.Len())
		for i := range xs {
			xs[i] = arr.At(i)
		}
		return f(m, xs)
	}
}

var uriNatives = map[string]NativeFunc{
	"String.fromCharCodeArray":  spreadOf(strFromCharCode),
	"String.fromCodePointArray": spreadOf(strFromCodePoint),
	"String.fromCharCode":       strFromCharCode,
	"String.fromCodePoint":      strFromCodePoint,
	"URI.encodeComponent":       uriEncode(uriUnreserved),
	"URI.encode":                uriEncode(uriUnreserved + uriReserved),
	"URI.decodeComponent":       uriDecode(""),
	"URI.decode":                uriDecode(uriReserved),
}
