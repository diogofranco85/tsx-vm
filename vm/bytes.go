package vm

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"math"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// Bytes (stage 16a): the storage behind Uint8Array and Buffer. The class is
// written in TSX-VM (stdlib/modules/bytes.tsv) and keeps one *Bytes in its
// first field; every native below takes the class instance and reads that
// field, so a Buffer, a Uint8Array and a user subclass of either all work.
//
// A *Bytes is a heap value of its own so the collector accounts for its bytes
// (sizeOf) and `--max-memory` limits them. subarray shares memory, as in JS:
// the view is a second *Bytes over a sub-slice of the same Go array.
//
// ponytail: a view is accounted at its own length although the memory is
// shared, which over-counts; use a shared-backing counter if programs make
// many large views.
type Bytes struct {
	gcHeader
	B []byte
}

const bytesBase = 32

// bytesOf is the *Bytes of a Uint8Array instance (its first field).
func bytesOf(v Value) *Bytes {
	o := asObj(v)
	if len(o.Fields) == 0 { // a class of that name without the layout, from a crafted image
		panic(kindMismatch("internal: " + o.Shape.Info.Name + " is not a Uint8Array: it has no buffer field"))
	}
	return asBytes(o.Fields[0])
}

// toUint8 is ToUint8: truncate, then wrap modulo 256; NaN and infinities
// are 0.
func toUint8(x float64) byte {
	if math.IsNaN(x) || math.IsInf(x, 0) {
		return 0
	}
	r := math.Mod(math.Trunc(x), 256)
	if r < 0 {
		r += 256
	}
	return byte(r)
}

// maxBytes bounds one buffer; the memory limit, when set, is stricter.
const maxBytes = 1 << 31

// newBytes allocates n zeroed bytes, honouring the VM's memory limit before
// the Go allocator is asked.
func newBytes(m *Machine, n float64) (*Bytes, error) {
	if n < 0 || n != math.Trunc(n) || n > maxBytes {
		return nil, plainError(KindRangeError, "Invalid typed array length: %s", FormatNumber(n))
	}
	if err := m.fitsErr(bytesBase + int(n)); err != nil {
		return nil, err
	}
	return &Bytes{B: make([]byte, int(n))}, nil
}

// ownBytes wraps b, checking the memory limit first.
func ownBytes(m *Machine, b []byte) (Value, error) {
	if err := m.fitsErr(bytesBase + len(b)); err != nil {
		return Null, err
	}
	return Ref(&Bytes{B: b}), nil
}

// --- encodings ---

type encoding int

const (
	encUTF8 encoding = iota
	encHex
	encBase64
	encBase64URL
	encLatin1
	encASCII
)

// parseEncoding reads a Node encoding name; null means utf8.
func parseEncoding(v Value) (encoding, error) {
	s, ok := tryStr(v)
	if !ok {
		return encUTF8, nil
	}
	switch strings.ToLower(s) {
	case "utf8", "utf-8":
		return encUTF8, nil
	case "hex":
		return encHex, nil
	case "base64":
		return encBase64, nil
	case "base64url":
		return encBase64URL, nil
	case "latin1", "binary":
		return encLatin1, nil
	case "ascii":
		return encASCII, nil
	}
	return 0, plainError(KindTypeError, "Unknown encoding: %s", s)
}

// encodeString is Buffer.from(s, enc): the bytes a string means in enc.
func encodeString(s string, enc encoding) []byte {
	switch enc {
	case encHex:
		// Node stops at the first pair that is not hex and drops an odd tail.
		var out []byte
		for i := 0; i+1 < len(s); i += 2 {
			b, err := hex.DecodeString(s[i : i+2])
			if err != nil {
				break
			}
			out = append(out, b[0])
		}
		return out
	case encBase64, encBase64URL:
		return decodeBase64Lenient(s)
	case encLatin1, encASCII:
		// One byte per UTF-16 unit, built without the []rune and []uint16
		// intermediates (about 6 times the input).
		out := make([]byte, 0, len(s))
		for _, r := range s {
			if r >= 0x10000 {
				r1, r2 := utf16.EncodeRune(r)
				out = append(out, byte(r1), byte(r2))
			} else {
				out = append(out, byte(r))
			}
		}
		return out
	}
	return []byte(s)
}

// decodeBase64Lenient reads both alphabets, skips every other character
// (whitespace included), stops at '=' and keeps a trailing partial group, as
// Node's decoder does.
func decodeBase64Lenient(s string) []byte {
	out := make([]byte, 0, len(s)*3/4)
	var acc uint32
	n := 0
loop:
	for i := 0; i < len(s); i++ {
		c := s[i]
		var v uint32
		switch {
		case c >= 'A' && c <= 'Z':
			v = uint32(c - 'A')
		case c >= 'a' && c <= 'z':
			v = uint32(c-'a') + 26
		case c >= '0' && c <= '9':
			v = uint32(c-'0') + 52
		case c == '+' || c == '-':
			v = 62
		case c == '/' || c == '_':
			v = 63
		case c == '=':
			break loop
		default:
			continue
		}
		acc = acc<<6 | v
		if n++; n == 4 {
			out = append(out, byte(acc>>16), byte(acc>>8), byte(acc))
			acc, n = 0, 0
		}
	}
	switch n {
	case 2:
		out = append(out, byte(acc>>4))
	case 3:
		out = append(out, byte(acc>>10), byte(acc>>2))
	}
	return out
}

// decodeBytes is buf.toString(enc).
func decodeBytes(b []byte, enc encoding) string {
	switch enc {
	case encHex:
		return hex.EncodeToString(b)
	case encBase64:
		return base64.StdEncoding.EncodeToString(b)
	case encBase64URL:
		return base64.RawURLEncoding.EncodeToString(b)
	case encLatin1:
		rs := make([]rune, len(b))
		for i, c := range b {
			rs[i] = rune(c)
		}
		return string(rs)
	case encASCII:
		rs := make([]rune, len(b))
		for i, c := range b {
			rs[i] = rune(c & 0x7f)
		}
		return string(rs)
	}
	s, _ := decodeUTF8(b, false)
	return s
}

// decodeUTF8 is the WHATWG UTF-8 decoder: every maximal invalid subpart
// becomes one U+FFFD (which differs from Go's one per byte). With fatal it
// stops at the first one and reports false.
func decodeUTF8(b []byte, fatal bool) (string, bool) {
	var sb strings.Builder
	sb.Grow(len(b))
	var cp rune
	needed, seen := 0, 0
	lower, upper := byte(0x80), byte(0xbf)
	bad := func() bool {
		cp, needed, seen, lower, upper = 0, 0, 0, 0x80, 0xbf
		sb.WriteRune(utf8.RuneError)
		return fatal
	}
	for i := 0; i < len(b); i++ {
		c := b[i]
		if needed == 0 {
			switch {
			case c <= 0x7f:
				sb.WriteByte(c)
			case c >= 0xc2 && c <= 0xdf:
				needed, cp = 1, rune(c&0x1f)
			case c >= 0xe0 && c <= 0xef:
				if c == 0xe0 {
					lower = 0xa0
				}
				if c == 0xed {
					upper = 0x9f
				}
				needed, cp = 2, rune(c&0xf)
			case c >= 0xf0 && c <= 0xf4:
				if c == 0xf0 {
					lower = 0x90
				}
				if c == 0xf4 {
					upper = 0x8f
				}
				needed, cp = 3, rune(c&7)
			default:
				if bad() {
					return "", false
				}
			}
			continue
		}
		if c < lower || c > upper {
			if bad() {
				return "", false
			}
			i-- // the byte starts a new sequence
			continue
		}
		lower, upper = 0x80, 0xbf
		cp = cp<<6 | rune(c&0x3f)
		if seen++; seen == needed {
			sb.WriteRune(cp)
			cp, needed, seen = 0, 0, 0
		}
	}
	if needed != 0 && bad() {
		return "", false
	}
	return sb.String(), true
}

// --- natives ---

func init() {
	register(map[string]NativeFunc{
		"Bytes.alloc": func(m *Machine, a []Value) (Value, error) {
			b, err := newBytes(m, asNum(a[0]))
			if err != nil {
				return Null, err
			}
			return Ref(b), nil
		},
		"Bytes.fromArray": func(m *Machine, a []Value) (Value, error) {
			src := asArr(a[0])
			b, err := newBytes(m, float64(src.Len()))
			if err != nil {
				return Null, err
			}
			for i := range b.B {
				b.B[i] = toUint8(asNum(src.At(i)))
			}
			return Ref(b), nil
		},
		"Bytes.copy": func(m *Machine, a []Value) (Value, error) {
			return ownBytes(m, bytes.Clone(bytesOf(a[0]).B))
		},
		// view shares memory with the receiver: subarray.
		"Bytes.view": func(m *Machine, a []Value) (Value, error) {
			src := bytesOf(a[0]).B
			from, to := relativeIndex(asNum(a[1]), len(src)), relativeIndex(asNum(a[2]), len(src))
			to = max(from, to)
			return Ref(&Bytes{B: src[from:to:to]}), nil
		},
		"Bytes.slice": func(m *Machine, a []Value) (Value, error) {
			src := bytesOf(a[0]).B
			from, to := relativeIndex(asNum(a[1]), len(src)), relativeIndex(asNum(a[2]), len(src))
			to = max(from, to)
			return ownBytes(m, bytes.Clone(src[from:to]))
		},
		"Bytes.get": func(_ *Machine, a []Value) (Value, error) {
			b := bytesOf(a[0]).B
			i, err := checkIndex(asNum(a[1]), len(b), "a Uint8Array")
			if err != nil {
				return Null, err
			}
			return Num(float64(b[i])), nil
		},
		"Bytes.len": func(_ *Machine, a []Value) (Value, error) { return Num(float64(len(bytesOf(a[0]).B))), nil },
		"Bytes.toArray": func(m *Machine, a []Value) (Value, error) {
			b := bytesOf(a[0]).B
			out := newNumArray(len(b))
			for i, c := range b {
				out.nums[i] = float64(c)
			}
			return Ref(out), nil
		},
		"Bytes.concat": func(m *Machine, a []Value) (Value, error) {
			sum := 0
			for _, v := range asArr(a[0]).Slots() { // a Uint8Array[], never compact
				sum += len(bytesOf(v).B)
			}
			if err := m.fitsErr(bytesBase + sum); err != nil {
				return Null, err
			}
			out := make([]byte, 0, sum)
			for _, v := range asArr(a[0]).Slots() {
				out = append(out, bytesOf(v).B...)
			}
			if total := a[1]; !isNull(total) {
				n, err := newBytes(m, asNum(total))
				if err != nil {
					return Null, err
				}
				copy(n.B, out) // a longer total pads with zeros, a shorter one cuts
				return Ref(n), nil
			}
			return ownBytes(m, out)
		},
		"Bytes.equals": func(_ *Machine, a []Value) (Value, error) {
			return Bool(bytes.Equal(bytesOf(a[0]).B, bytesOf(a[1]).B)), nil
		},
		"Bytes.fromString": func(m *Machine, a []Value) (Value, error) {
			enc, err := parseEncoding(a[1])
			if err != nil {
				return Null, err
			}
			// ponytail: the bound is a worst case (2 bytes per input byte); exact sizes need a sizing pass per encoding.
			if err := m.fitsErr(bytesBase + 2*len(asStr(a[0]))); err != nil {
				return Null, err
			}
			return ownBytes(m, encodeString(asStr(a[0]), enc))
		},
		"Bytes.toString": func(m *Machine, a []Value) (Value, error) {
			enc, err := parseEncoding(a[1])
			if err != nil {
				return Null, err
			}
			b := bytesOf(a[0]).B
			from, to := relativeIndex(asNum(a[2]), len(b)), relativeIndex(asNum(a[3]), len(b))
			to = max(from, to)
			// ponytail: worst-case output is 3 bytes per input byte (hex 2, invalid UTF-8 3).
			if err := m.fitsErr(3 * (to - from)); err != nil {
				return Null, err
			}
			return Str(decodeBytes(b[from:to], enc)), nil
		},
		"Bytes.byteLength": func(m *Machine, a []Value) (Value, error) {
			enc, err := parseEncoding(a[1])
			if err != nil {
				return Null, err
			}
			// The result is at most len(s) bytes, but it is built to be counted.
			if err := m.fitsErr(len(asStr(a[0]))); err != nil {
				return Null, err
			}
			return Num(float64(len(encodeString(asStr(a[0]), enc)))), nil
		},
		"Bytes.decode": func(_ *Machine, a []Value) (Value, error) {
			b := bytesOf(a[0]).B
			if !asBool(a[2]) { // ignoreBOM false: a leading BOM is dropped
				b = bytes.TrimPrefix(b, []byte{0xef, 0xbb, 0xbf})
			}
			s, ok := decodeUTF8(b, asBool(a[1]))
			if !ok {
				return Null, plainError(KindTypeError, "The encoded data was not valid for encoding utf-8")
			}
			return Str(s), nil
		},
		"Bytes.encode": func(m *Machine, a []Value) (Value, error) {
			return ownBytes(m, []byte(asStr(a[0])))
		},
		"Text.btoa": func(_ *Machine, a []Value) (Value, error) {
			s := asStr(a[0])
			raw := make([]byte, 0, len(s))
			for _, r := range s {
				if r > 0xff {
					return Null, plainError("InvalidCharacterError", "Invalid character")
				}
				raw = append(raw, byte(r))
			}
			return Str(base64.StdEncoding.EncodeToString(raw)), nil
		},
		"Text.atob": func(_ *Machine, a []Value) (Value, error) {
			// The forgiving-base64 decode of the HTML spec: ASCII whitespace
			// is dropped, one or two trailing '=' are allowed when they
			// complete a group, and anything else outside the alphabet fails.
			in := strings.Map(func(r rune) rune {
				if r == ' ' || r == '\t' || r == '\n' || r == '\f' || r == '\r' {
					return -1
				}
				return r
			}, asStr(a[0]))
			if len(in)%4 == 0 {
				in = strings.TrimSuffix(strings.TrimSuffix(in, "="), "=")
			}
			if len(in)%4 == 1 || strings.ContainsFunc(in, func(r rune) bool {
				return !(r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '+' || r == '/')
			}) {
				return Null, plainError("InvalidCharacterError", "The string to be decoded is not correctly encoded.")
			}
			return Str(decodeBytes(decodeBase64Lenient(in), encLatin1)), nil
		},
	}, true)
	register(map[string]NativeFunc{
		"Bytes.set": func(_ *Machine, a []Value) (Value, error) {
			b := bytesOf(a[0]).B
			i, err := checkIndex(asNum(a[1]), len(b), "a Uint8Array")
			if err != nil {
				return Null, err
			}
			b[i] = toUint8(asNum(a[2]))
			return Null, nil
		},
		"Bytes.fill": func(_ *Machine, a []Value) (Value, error) {
			b := bytesOf(a[0]).B
			from, to := relativeIndex(asNum(a[2]), len(b)), relativeIndex(asNum(a[3]), len(b))
			v := toUint8(asNum(a[1]))
			for i := from; i < to; i++ {
				b[i] = v
			}
			return Null, nil
		},
		// setBytes and setArray are Uint8Array.prototype.set: they copy src
		// at offset, and a source that does not fit is a RangeError.
		"Bytes.setBytes": func(_ *Machine, a []Value) (Value, error) {
			dst, src := bytesOf(a[0]).B, bytesOf(a[1]).B
			off, err := setOffset(asNum(a[2]), len(dst), len(src))
			if err != nil {
				return Null, err
			}
			copy(dst[off:], src) // copy handles overlapping views
			return Null, nil
		},
		"Bytes.setArray": func(_ *Machine, a []Value) (Value, error) {
			dst, src := bytesOf(a[0]).B, asArr(a[1])
			off, err := setOffset(asNum(a[2]), len(dst), src.Len())
			if err != nil {
				return Null, err
			}
			for i := 0; i < src.Len(); i++ {
				dst[off+i] = toUint8(asNum(src.At(i)))
			}
			return Null, nil
		},
	}, false)
}

// setOffset validates the offset of Uint8Array.set.
func setOffset(x float64, dst, src int) (int, error) {
	off := toInteger(x)
	if off < 0 || off+float64(src) > float64(dst) {
		return 0, plainError(KindRangeError, "offset is out of bounds")
	}
	return int(off), nil
}

// bytesJSON returns the storage of a Uint8Array or Buffer and whether it is a
// Buffer, or ok=false for any other object.
func bytesJSON(o *Object) (bs *Bytes, isBuffer, ok bool) {
	if len(o.Fields) == 0 {
		return nil, false, false
	}
	bs, ok = tryBytes(o.Fields[0])
	if !ok {
		return nil, false, false
	}
	for s := o.Shape; s != nil; s = s.Super {
		if s.Info.Name == "Buffer" {
			return bs, true, true
		}
	}
	return bs, false, true
}

// inspectBytes prints a Uint8Array or Buffer the way Node does, or reports
// false for an object that is neither.
func inspectBytes(o *Object) (string, bool) {
	if len(o.Fields) == 0 {
		return "", false
	}
	bs, ok := tryBytes(o.Fields[0])
	if !ok {
		return "", false
	}
	for s := o.Shape; s != nil; s = s.Super {
		if s.Info.Name == "Buffer" {
			const limit = 50
			var sb strings.Builder
			sb.WriteString("<Buffer ")
			n := min(len(bs.B), limit)
			for i := 0; i < n; i++ {
				if i > 0 {
					sb.WriteByte(' ')
				}
				fmt.Fprintf(&sb, "%02x", bs.B[i])
			}
			if len(bs.B) > limit {
				fmt.Fprintf(&sb, " ... %d more byte%s", len(bs.B)-limit, plural(len(bs.B)-limit))
			}
			sb.WriteByte('>')
			return sb.String(), true
		}
	}
	const limit = 100
	n := min(len(bs.B), limit)
	parts := make([]string, n)
	for i := 0; i < n; i++ {
		parts[i] = fmt.Sprint(bs.B[i])
	}
	if len(bs.B) > limit {
		parts = append(parts, fmt.Sprintf("... %d more item%s", len(bs.B)-limit, plural(len(bs.B)-limit)))
	}
	body := "[]"
	if len(parts) > 0 {
		body = "[ " + strings.Join(parts, ", ") + " ]"
	}
	return fmt.Sprintf("%s(%d) %s", o.Shape.Info.Name, len(bs.B), body), true
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}
