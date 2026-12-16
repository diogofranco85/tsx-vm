package vm

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"math"
	"math/big"
	"slices"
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
const maxBytes = 1<<31 - 1

// newBytes allocates n zeroed bytes, honouring the VM's memory limit before
// the Go allocator is asked.
func newBytes(m *Machine, n float64) (*Bytes, error) {
	if n < 0 || n != math.Trunc(n) || n > maxBytes {
		return nil, bufferError(KindRangeError, "ERR_OUT_OF_RANGE", "Invalid typed array length: %s", FormatNumber(n))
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
	encUTF16LE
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
	case "utf16le", "utf-16le", "ucs2", "ucs-2":
		return encUTF16LE, nil
	}
	return 0, bufferError(KindTypeError, "ERR_UNKNOWN_ENCODING", "Unknown encoding: %s", s)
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
	case encUTF16LE:
		units := utf16.Encode([]rune(s))
		out := make([]byte, 2*len(units))
		for i, u := range units {
			out[2*i], out[2*i+1] = byte(u), byte(u>>8)
		}
		return out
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
	case encUTF16LE:
		units := make([]uint16, len(b)/2) // an odd last byte is dropped
		for i := range units {
			units[i] = uint16(b[2*i]) | uint16(b[2*i+1])<<8
		}
		return string(utf16.Decode(units))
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
			if err := m.fitsErr(8 * len(b)); err != nil {
				return Null, err
			}
			out := newNumArray(len(b))
			for i, c := range b {
				out.nums[i] = float64(c)
			}
			return Ref(out), nil
		},
		// write is buf.write(string, offset, length, encoding): it encodes the
		// whole string, then keeps what fits, never half a character.
		"Bytes.write": func(m *Machine, a []Value) (Value, error) {
			enc, err := parseEncoding(a[4])
			if err != nil {
				return Null, err
			}
			dst := bytesOf(a[0]).B
			off := clampIndex(asNum(a[2]), len(dst))
			room := min(clampIndex(asNum(a[3]), len(dst)-off), len(dst)-off)
			if err := m.fitsErr(bytesBase + 2*len(asStr(a[1]))); err != nil {
				return Null, err
			}
			src := encodeString(asStr(a[1]), enc)
			n := min(len(src), room)
			switch enc {
			case encUTF8:
				for n > 0 && n < len(src) && !utf8.RuneStart(src[n]) {
					n--
				}
			case encUTF16LE:
				n &^= 1
			}
			copy(dst[off:], src[:n])
			return Num(float64(n)), nil
		},
		// indexOf follows Node's bidirectionalIndexOf: a negative offset
		// counts from the end; an empty needle answers the clamped offset.
		"Bytes.indexOf": func(_ *Machine, a []Value) (Value, error) {
			hay, needle := bytesOf(a[0]).B, bytesOf(a[1]).B
			return Num(float64(indexOfBytes(hay, needle, asNum(a[2]), asBool(a[3])))), nil
		},
		"Bytes.compare": func(_ *Machine, a []Value) (Value, error) {
			x, y := bytesOf(a[0]).B, bytesOf(a[1]).B
			xs, xe := clampIndex(asNum(a[2]), len(x)), clampIndex(asNum(a[3]), len(x))
			ys, ye := clampIndex(asNum(a[4]), len(y)), clampIndex(asNum(a[5]), len(y))
			return Num(float64(bytes.Compare(x[xs:max(xs, xe)], y[ys:max(ys, ye)]))), nil
		},
		"Bytes.isUtf8": func(_ *Machine, a []Value) (Value, error) {
			return Bool(utf8.Valid(bytesOf(a[0]).B)), nil
		},
		"Bytes.isAscii": func(_ *Machine, a []Value) (Value, error) {
			for _, c := range bytesOf(a[0]).B {
				if c >= 0x80 {
					return Bool(false), nil
				}
			}
			return Bool(true), nil
		},
		// readInt reads n (1..6) bytes as an integer; 48 bits fit a float64.
		"Bytes.readInt": func(_ *Machine, a []Value) (Value, error) {
			b := bytesOf(a[0]).B
			n, err := checkByteLength(asNum(a[2]))
			if err != nil {
				return Null, err
			}
			off, err := checkOffset(asNum(a[1]), len(b), n)
			if err != nil {
				return Null, err
			}
			var x uint64
			for i := 0; i < n; i++ {
				c := b[off+i]
				if asBool(a[4]) { // little endian
					x |= uint64(c) << (8 * i)
				} else {
					x = x<<8 | uint64(c)
				}
			}
			if asBool(a[3]) && x>>(8*n-1)&1 == 1 {
				return Num(float64(int64(x) - int64(1)<<(8*n))), nil
			}
			return Num(float64(x)), nil
		},
		"Bytes.readFloat": func(_ *Machine, a []Value) (Value, error) {
			b := bytesOf(a[0]).B
			off, err := checkOffset(asNum(a[1]), len(b), int(asNum(a[2])))
			if err != nil {
				return Null, err
			}
			if asNum(a[2]) == 4 {
				return Num(float64(math.Float32frombits(uint32(getUint(b[off:], 4, asBool(a[3])))))), nil
			}
			return Num(math.Float64frombits(getUint(b[off:], 8, asBool(a[3])))), nil
		},
		"Bytes.readBig": func(_ *Machine, a []Value) (Value, error) {
			b := bytesOf(a[0]).B
			off, err := checkOffset(asNum(a[1]), len(b), 8)
			if err != nil {
				return Null, err
			}
			x := getUint(b[off:], 8, asBool(a[3]))
			if asBool(a[2]) {
				return Big(big.NewInt(int64(x))), nil
			}
			return Big(new(big.Int).SetUint64(x)), nil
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
				return Null, bufferError(KindTypeError, "ERR_ENCODING_INVALID_ENCODED_DATA", "The encoded data was not valid for encoding utf-8")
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
		"Bytes.writeInt": func(_ *Machine, a []Value) (Value, error) {
			b, signed := bytesOf(a[0]).B, asBool(a[5])
			n, err := checkByteLength(asNum(a[3]))
			if err != nil {
				return Null, err
			}
			v := asNum(a[1])
			if err := checkIntRange(v, n, signed); err != nil {
				return Null, err
			}
			off, err := checkOffset(asNum(a[2]), len(b), n)
			if err != nil {
				return Null, err
			}
			x := uint64(int64(toInteger(v)))
			putUint(b[off:], x, n, asBool(a[4]))
			return Null, nil
		},
		"Bytes.writeFloat": func(_ *Machine, a []Value) (Value, error) {
			b, v := bytesOf(a[0]).B, asNum(a[1])
			off, err := checkOffset(asNum(a[2]), len(b), int(asNum(a[3])))
			if err != nil {
				return Null, err
			}
			if asNum(a[3]) == 4 {
				putUint(b[off:], uint64(math.Float32bits(float32(v))), 4, asBool(a[4]))
			} else {
				putUint(b[off:], math.Float64bits(v), 8, asBool(a[4]))
			}
			return Null, nil
		},
		// writeBig stores the low 64 bits (two's complement); the range is
		// checked by the caller.
		"Bytes.writeBig": func(_ *Machine, a []Value) (Value, error) {
			b, signed := bytesOf(a[0]).B, asBool(a[4])
			if err := checkBigRange(asBig(a[1]), signed); err != nil {
				return Null, err
			}
			off, err := checkOffset(asNum(a[2]), len(b), 8)
			if err != nil {
				return Null, err
			}
			v := new(big.Int).And(asBig(a[1]), new(big.Int).SetUint64(math.MaxUint64))
			putUint(b[off:], v.Uint64(), 8, asBool(a[3]))
			return Null, nil
		},
		"Bytes.swap": func(_ *Machine, a []Value) (Value, error) {
			b, n := bytesOf(a[0]).B, int(asNum(a[1]))
			for i := 0; i+n <= len(b); i += n {
				slices.Reverse(b[i : i+n])
			}
			return Null, nil
		},
		"Bytes.reverse": func(_ *Machine, a []Value) (Value, error) {
			slices.Reverse(bytesOf(a[0]).B)
			return Null, nil
		},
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
		return 0, bufferError(KindRangeError, "ERR_BUFFER_OUT_OF_BOUNDS", "offset is out of bounds")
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

// getUint reads n bytes of b as an unsigned integer.
func getUint(b []byte, n int, le bool) uint64 {
	var x uint64
	for i := 0; i < n; i++ {
		if le {
			x |= uint64(b[i]) << (8 * i)
		} else {
			x = x<<8 | uint64(b[i])
		}
	}
	return x
}

// putUint writes the low n bytes of x into b.
func putUint(b []byte, x uint64, n int, le bool) {
	for i := 0; i < n; i++ {
		c := byte(x >> (8 * i))
		if le {
			b[i] = c
		} else {
			b[n-1-i] = c
		}
	}
}

// indexOfBytes is Node's bidirectionalIndexOf on bytes (src/node_buffer.cc,
// IndexOfOffset): the offset may be negative or past the end, NaN means the
// default direction start.
func indexOfBytes(hay, needle []byte, offset float64, forward bool) int {
	n, nl := float64(len(hay)), float64(len(needle))
	if math.IsNaN(offset) {
		offset = 0
		if !forward {
			offset = n
		}
	}
	offset = math.Trunc(offset)
	var opt float64
	switch {
	case offset < 0 && offset+n >= 0:
		opt = n + offset
	case offset < 0:
		if forward || nl == 0 {
			opt = 0
		} else {
			opt = -1
		}
	case offset+nl <= n:
		opt = offset
	case nl == 0:
		opt = n
	case forward:
		opt = -1
	default:
		opt = n - 1
	}
	if nl == 0 {
		return int(opt)
	}
	if n == 0 || opt <= -1 || n < nl || (forward && nl+opt > n) {
		return -1
	}
	o := int(opt)
	if forward {
		if i := bytes.Index(hay[o:], needle); i >= 0 {
			return o + i
		}
		return -1
	}
	return bytes.LastIndex(hay[:min(o+len(needle), len(hay))], needle)
}

// Node's ERR_OUT_OF_RANGE messages for the binary readers and writers
// (lib/internal/buffer.js, lib/internal/errors.js).

// bufferError is Node's error of a Buffer: a RangeError or TypeError subclass
// (BufferRangeError, BufferTypeError, in stdlib/error.tsv) with its `code`.
func bufferError(kind, code, format string, args ...any) error {
	return &kindError{kind: "Buffer" + kind, code: code, plain: true, msg: fmt.Sprintf(format, args...)}
}

func outOfRange(name, rng, received string) error {
	return bufferError(KindRangeError, "ERR_OUT_OF_RANGE", "The value of \"%s\" is out of range. It must be %s. Received %s", name, rng, received)
}

// sepDigits is addNumericalSeparator: underscores every three digits.
func sepDigits(s string) string {
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	var sb strings.Builder
	for i, c := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			sb.WriteByte('_')
		}
		sb.WriteRune(c)
	}
	if neg {
		return "-" + sb.String()
	}
	return sb.String()
}

func receivedNum(x float64) string {
	s := FormatNumber(x)
	if x == math.Trunc(x) && math.Abs(x) > 1<<32 && !strings.ContainsAny(s, "e") {
		return sepDigits(s)
	}
	return s
}

// checkOffset validates offset for an access of n bytes (boundsError).
func checkOffset(off float64, length, n int) (int, error) {
	if off != math.Trunc(off) || math.IsInf(off, 0) {
		return 0, outOfRange("offset", "an integer", receivedNum(off))
	}
	limit := length - n
	if limit < 0 {
		return 0, bufferError(KindRangeError, "ERR_BUFFER_OUT_OF_BOUNDS", "Attempt to access memory outside buffer bounds")
	}
	if off < 0 || off > float64(limit) {
		return 0, outOfRange("offset", fmt.Sprintf(">= 0 and <= %d", limit), receivedNum(off))
	}
	return int(off), nil
}

func checkByteLength(n float64) (int, error) {
	if n != math.Trunc(n) {
		return 0, outOfRange("byteLength", "an integer", receivedNum(n))
	}
	if n < 1 || n > 6 {
		return 0, outOfRange("byteLength", ">= 1 and <= 6", receivedNum(n))
	}
	return int(n), nil
}

func checkIntRange(v float64, n int, signed bool) error {
	bits := 8 * n
	lo, hi := 0.0, math.Ldexp(1, bits)-1
	if signed {
		lo, hi = -math.Ldexp(1, bits-1), math.Ldexp(1, bits-1)-1
	}
	if v >= lo && v <= hi || math.IsNaN(v) {
		return nil
	}
	var rng string
	switch {
	case n > 4 && !signed:
		rng = fmt.Sprintf(">= 0 and < 2 ** %d", bits)
	case n > 4:
		rng = fmt.Sprintf(">= -(2 ** %d) and < 2 ** %d", bits-1, bits-1)
	default:
		rng = fmt.Sprintf(">= %s and <= %s", FormatNumber(lo), FormatNumber(hi))
	}
	return outOfRange("value", rng, receivedNum(v))
}

func checkBigRange(v *big.Int, signed bool) error {
	lo, hi := new(big.Int), new(big.Int).Lsh(big.NewInt(1), 64)
	rng := ">= 0n and < 2n ** 64n"
	if signed {
		lo, hi = new(big.Int).Neg(new(big.Int).Lsh(big.NewInt(1), 63)), new(big.Int).Lsh(big.NewInt(1), 63)
		rng = ">= -(2n ** 63n) and < 2n ** 63n"
	}
	if v.Cmp(lo) >= 0 && v.Cmp(hi) < 0 {
		return nil
	}
	recv := v.String()
	if v.CmpAbs(big.NewInt(1<<32)) > 0 {
		recv = sepDigits(recv)
	}
	return outOfRange("value", rng, recv+"n")
}
