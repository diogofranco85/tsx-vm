package vm

import (
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/subtle"
	"fmt"
	"hash"
	"math"
	"math/big"
	"strings"

	"golang.org/x/crypto/argon2"
)

// crypto natives (stage 16a). Hashes and HMACs run on the VM's turn: they are
// fast and need the bytes of a VM value. Argon2 is the one slow primitive, so
// it runs on a goroutine and completes through the completion queue.

// hashFor maps a Node algorithm name to its constructor.
func hashFor(name string) (func() hash.Hash, error) {
	switch strings.ToLower(name) {
	case "sha256":
		return sha256.New, nil
	case "sha512":
		return sha512.New, nil
	case "sha1":
		return sha1.New, nil
	case "md5":
		return md5.New, nil
	}
	return nil, plainError(KindError, "Digest method not supported: %s", name)
}

// argon2 limits. A PHC string comes from outside the program (a database, a
// request), so a malicious one must not be able to demand unbounded work.
const (
	argonMaxMemory  = 1 << 20 // KiB: 1 GiB
	argonMaxTime    = 64
	argonMaxThreads = 16
	argonMaxOut     = 1024
	argonMinSalt    = 8
)

func init() {
	register(map[string]NativeFunc{
		"Crypto.hash": func(m *Machine, a []Value) (Value, error) {
			mk, err := hashFor(a[0].(string))
			if err != nil {
				return nil, err
			}
			h := mk()
			h.Write(bytesOf(a[1]).B)
			return ownBytes(m, h.Sum(nil))
		},
		"Crypto.hmac": func(m *Machine, a []Value) (Value, error) {
			mk, err := hashFor(a[0].(string))
			if err != nil {
				return nil, err
			}
			h := hmac.New(mk, bytesOf(a[1]).B)
			h.Write(bytesOf(a[2]).B)
			return ownBytes(m, h.Sum(nil))
		},
		"Crypto.randomBytes": func(m *Machine, a []Value) (Value, error) {
			b, err := newBytes(m, a[0].(float64))
			if err != nil {
				return nil, err
			}
			if _, err := rand.Read(b.B); err != nil {
				return nil, plainError(KindError, "the system random source failed: %v", err)
			}
			return b, nil
		},
		"Crypto.fillRandom": func(_ *Machine, a []Value) (Value, error) {
			b := bytesOf(a[0]).B
			if len(b) > 65536 {
				return nil, plainError(KindRangeError, "The ArrayBufferView's byte length (%d) exceeds the number of bytes of entropy available via this API (65536)", len(b))
			}
			if _, err := rand.Read(b); err != nil {
				return nil, plainError(KindError, "the system random source failed: %v", err)
			}
			return nil, nil
		},
		"Crypto.randomInt": func(_ *Machine, a []Value) (Value, error) {
			lo, hi := a[0].(float64), a[1].(float64)
			if lo != math.Trunc(lo) || hi != math.Trunc(hi) || math.Abs(lo) > 1<<53 || math.Abs(hi) > 1<<53 {
				return nil, plainError(KindRangeError, "The arguments must be safe integers")
			}
			if hi <= lo {
				return nil, plainError(KindRangeError, "The value of \"max\" is out of range. It must be greater than the value of \"min\" (%s). Received %s", FormatNumber(lo), FormatNumber(hi))
			}
			n, err := rand.Int(rand.Reader, big.NewInt(int64(hi-lo)))
			if err != nil {
				return nil, plainError(KindError, "the system random source failed: %v", err)
			}
			return lo + float64(n.Int64()), nil
		},
		"Crypto.uuid": func(_ *Machine, _ []Value) (Value, error) {
			var u [16]byte
			if _, err := rand.Read(u[:]); err != nil {
				return nil, plainError(KindError, "the system random source failed: %v", err)
			}
			u[6] = u[6]&0x0f | 0x40 // version 4
			u[8] = u[8]&0x3f | 0x80 // variant 10
			return fmt.Sprintf("%x-%x-%x-%x-%x", u[0:4], u[4:6], u[6:8], u[8:10], u[10:]), nil
		},
		"Crypto.timingSafeEqual": func(_ *Machine, a []Value) (Value, error) {
			x, y := bytesOf(a[0]).B, bytesOf(a[1]).B
			if len(x) != len(y) {
				return nil, plainError(KindRangeError, "Input buffers must have the same byte length")
			}
			return subtle.ConstantTimeCompare(x, y) == 1, nil
		},
	}, true)
	register(map[string]NativeFunc{
		// argon2id(password, salt, time, memoryKiB, threads, length) derives
		// the raw key on a goroutine and resolves to its bytes.
		"Crypto.argon2id": func(m *Machine, a []Value) (Value, error) {
			t, mem, p, n := a[2].(float64), a[3].(float64), a[4].(float64), a[5].(float64)
			salt := bytesOf(a[1]).B
			switch {
			case t < 1 || t > argonMaxTime || t != math.Trunc(t):
				return nil, plainError(KindRangeError, "argon2: time cost must be an integer from 1 to %d, found %s", argonMaxTime, FormatNumber(t))
			case mem < 8 || mem > argonMaxMemory || mem != math.Trunc(mem):
				return nil, plainError(KindRangeError, "argon2: memory cost must be an integer from 8 to %d KiB, found %s", argonMaxMemory, FormatNumber(mem))
			case p < 1 || p > argonMaxThreads || p != math.Trunc(p) || mem < 8*p:
				return nil, plainError(KindRangeError, "argon2: parallelism must be an integer from 1 to %d, and the memory at least 8 KiB per lane, found %s", argonMaxThreads, FormatNumber(p))
			case n < 4 || n > argonMaxOut || n != math.Trunc(n):
				return nil, plainError(KindRangeError, "argon2: output length must be an integer from 4 to %d, found %s", argonMaxOut, FormatNumber(n))
			case len(salt) < argonMinSalt:
				return nil, plainError(KindRangeError, "argon2: the salt must have at least %d bytes", argonMinSalt)
			}
			// The goroutine gets private copies: it never reads VM memory.
			pw, sl := append([]byte(nil), bytesOf(a[0]).B...), append([]byte(nil), salt...)
			prom, done := m.beginAsync()
			go func() {
				done(argon2.IDKey(pw, sl, uint32(t), uint32(mem), uint8(p), uint32(n)), nil)
			}()
			return prom, nil
		},
	}, true)
}

// argon2idRaw is the primitive the natives use, exposed for the known-answer
// tests.
func argon2idRaw(pw, salt []byte, t, mem uint32, p uint8, n uint32) []byte {
	return argon2.IDKey(pw, salt, t, mem, p, n)
}
