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
	"runtime"
	"strings"

	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/blake2b"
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
	case "blake2b", "blake2b512":
		return func() hash.Hash { h, _ := blake2b.New512(nil); return h }, nil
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

// argonSem bounds the Argon2 jobs running at once (hash and verify): each one
// holds up to 1 GiB and several cores. The rest wait on their goroutine.
var argonSem = make(chan struct{}, max(1, min(4, runtime.GOMAXPROCS(0))))

func init() {
	register(map[string]NativeFunc{
		"Crypto.hash": func(m *Machine, a []Value) (Value, error) {
			mk, err := hashFor(asStr(a[0]))
			if err != nil {
				return Null, err
			}
			h := mk()
			h.Write(bytesOf(a[1]).B)
			return ownBytes(m, h.Sum(nil))
		},
		"Crypto.hmac": func(m *Machine, a []Value) (Value, error) {
			mk, err := hashFor(asStr(a[0]))
			if err != nil {
				return Null, err
			}
			h := hmac.New(mk, bytesOf(a[1]).B)
			h.Write(bytesOf(a[2]).B)
			return ownBytes(m, h.Sum(nil))
		},
		"Crypto.randomBytes": func(m *Machine, a []Value) (Value, error) {
			b, err := newBytes(m, asNum(a[0]))
			if err != nil {
				return Null, err
			}
			if _, err := rand.Read(b.B); err != nil {
				return Null, plainError(KindError, "the system random source failed: %v", err)
			}
			return Ref(b), nil
		},
		"Crypto.randomInt": func(_ *Machine, a []Value) (Value, error) {
			lo, hi := asNum(a[0]), asNum(a[1])
			if lo != math.Trunc(lo) || hi != math.Trunc(hi) || math.Abs(lo) > 1<<53 || math.Abs(hi) > 1<<53 {
				return Null, plainError(KindRangeError, "The arguments must be safe integers")
			}
			if hi <= lo {
				return Null, plainError(KindRangeError, "The value of \"max\" is out of range. It must be greater than the value of \"min\" (%s). Received %s", FormatNumber(lo), FormatNumber(hi))
			}
			n, err := rand.Int(rand.Reader, big.NewInt(int64(hi-lo)))
			if err != nil {
				return Null, plainError(KindError, "the system random source failed: %v", err)
			}
			return Num(lo + float64(n.Int64())), nil
		},
		"Crypto.uuid": func(_ *Machine, _ []Value) (Value, error) {
			var u [16]byte
			if _, err := rand.Read(u[:]); err != nil {
				return Null, plainError(KindError, "the system random source failed: %v", err)
			}
			u[6] = u[6]&0x0f | 0x40 // version 4
			u[8] = u[8]&0x3f | 0x80 // variant 10
			return Str(fmt.Sprintf("%x-%x-%x-%x-%x", u[0:4], u[4:6], u[6:8], u[8:10], u[10:])), nil
		},
		"Crypto.timingSafeEqual": func(_ *Machine, a []Value) (Value, error) {
			x, y := bytesOf(a[0]).B, bytesOf(a[1]).B
			if len(x) != len(y) {
				return Null, plainError(KindRangeError, "Input buffers must have the same byte length")
			}
			return Bool(subtle.ConstantTimeCompare(x, y) == 1), nil
		},
	}, true)
	register(map[string]NativeFunc{
		// argon2id(password, salt, time, memoryKiB, threads, length) derives
		// the raw key on a goroutine and resolves to its bytes.
		"Crypto.argon2id": func(m *Machine, a []Value) (Value, error) {
			t, mem, p, n := asNum(a[2]), asNum(a[3]), asNum(a[4]), asNum(a[5])
			salt := bytesOf(a[1]).B
			switch {
			case t < 1 || t > argonMaxTime || t != math.Trunc(t):
				return Null, plainError(KindRangeError, "argon2: time cost must be an integer from 1 to %d, found %s", argonMaxTime, FormatNumber(t))
			case mem < 8 || mem > argonMaxMemory || mem != math.Trunc(mem):
				return Null, plainError(KindRangeError, "argon2: memory cost must be an integer from 8 to %d KiB, found %s", argonMaxMemory, FormatNumber(mem))
			case p < 1 || p > argonMaxThreads || p != math.Trunc(p) || mem < 8*p:
				return Null, plainError(KindRangeError, "argon2: parallelism must be an integer from 1 to %d, and the memory at least 8 KiB per lane, found %s", argonMaxThreads, FormatNumber(p))
			case n < 4 || n > argonMaxOut || n != math.Trunc(n):
				return Null, plainError(KindRangeError, "argon2: output length must be an integer from 4 to %d, found %s", argonMaxOut, FormatNumber(n))
			case len(salt) < argonMinSalt:
				return Null, plainError(KindRangeError, "argon2: the salt must have at least %d bytes", argonMinSalt)
			}
			// The memory of the job counts against --max-memory, with the jobs in flight.
			need := int(mem) * 1024
			if err := m.fitsErr(m.argonBytes + need); err != nil {
				return Null, err
			}
			m.argonBytes += need
			// The goroutine gets private copies: it never reads VM memory.
			pw, sl := append([]byte(nil), bytesOf(a[0]).B...), append([]byte(nil), salt...)
			prom, done := m.beginAsyncWith(false)
			done.run(func() {
				argonSem <- struct{}{} // at most argonSlots jobs run at once
				key := argon2.IDKey(pw, sl, uint32(t), uint32(mem), uint8(p), uint32(n))
				<-argonSem
				done(func(m *Machine) (Value, error) {
					m.argonBytes -= need
					return m.hostValue(key), nil
				})
			})
			return Ref(prom), nil
		},
	}, true)
}

// argon2idRaw is the primitive the natives use, exposed for the known-answer
// tests.
func argon2idRaw(pw, salt []byte, t, mem uint32, p uint8, n uint32) []byte {
	return argon2.IDKey(pw, salt, t, mem, p, n)
}

func init() {
	register(map[string]NativeFunc{
		"Crypto.fillRandom": func(_ *Machine, a []Value) (Value, error) {
			b := bytesOf(a[0]).B
			if len(b) > 65536 {
				return Null, plainError(KindRangeError, "The ArrayBufferView's byte length (%d) exceeds the number of bytes of entropy available via this API (65536)", len(b))
			}
			if _, err := rand.Read(b); err != nil {
				return Null, plainError(KindError, "the system random source failed: %v", err)
			}
			return Null, nil
		},
	}, false)
}
