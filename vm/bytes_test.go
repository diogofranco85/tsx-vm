package vm_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/diogofranco85/tsx-vm/compiler"
	"github.com/diogofranco85/tsx-vm/vm"
)

// The expected output of every test below is what Node prints for the same
// program (Uint8Array, Buffer, TextEncoder, btoa/atob and util.inspect).

func TestUint8ArrayIndexingWrapsLikeJS(t *testing.T) {
	expect(t, `
const u = new Uint8Array([1, 2, 300, -1, 1.9])
u[0] = 257
u[1]++
u[2] += 10
console.log(u, u.length, u[3], u[4])
u[1] = NaN
u[0] = -0.5
console.log(u[0], u[1])
const z = new Uint8Array(3)
console.log(z, new Uint8Array(0), new Uint8Array(0).length)
try { u[5] } catch (e) { console.log(e.name) }
try { u[1.5] = 1 } catch (e) { console.log(e.name) }
try { new Uint8Array(-1) } catch (e) { console.log(e.name, e.message) }
`, "Uint8Array(5) [ 1, 3, 54, 255, 1 ] 5 255 1\n0 0\nUint8Array(3) [ 0, 0, 0 ] Uint8Array(0) [] 0\nRangeError\nRangeError\nRangeError Invalid typed array length: -1\n")
}

func TestUint8ArraySliceSubarraySetFill(t *testing.T) {
	expect(t, `
const u = new Uint8Array([1, 2, 3, 4, 5])
const s = u.slice(1, 3)
const v = u.subarray(2)
v[0] = 99
s[0] = 77
console.log(u, s, v, u.slice(-2), u.subarray(-2, -1), u.slice(4, 1))
const t = new Uint8Array(6)
t.set([9, 8], 1)
t.set(new Uint8Array([7, 7]), 4)
t.set(u.subarray(0, 2), 2)
console.log(t, t.fill(5, 0, 2), new Uint8Array(3).fill(300))
try { t.set([1, 2], 5) } catch (e) { console.log(e.name, e.message) }
let sum = 0
for (const b of u) { sum += b }
console.log(sum, new Uint8Array(u).length, u.values())
t.set(t.subarray(0, 3), 1)
console.log(t)
`, "Uint8Array(5) [ 1, 2, 99, 4, 5 ] Uint8Array(2) [ 77, 3 ] Uint8Array(3) [ 99, 4, 5 ] Uint8Array(2) [ 4, 5 ] Uint8Array(1) [ 4 ] Uint8Array(0) []\n"+
		"Uint8Array(6) [ 5, 5, 1, 2, 7, 7 ] Uint8Array(6) [ 5, 5, 1, 2, 7, 7 ] Uint8Array(3) [ 44, 44, 44 ]\n"+
		"RangeError offset is out of bounds\n111 5 [ 1, 2, 99, 4, 5 ]\nUint8Array(6) [ 5, 5, 5, 1, 7, 7 ]\n")
}

func TestBufferApi(t *testing.T) {
	src, _ := os.ReadFile("testdata/buffer.tsv")
	want, _ := os.ReadFile("testdata/buffer.out")
	expect(t, string(src), string(want))
}

func TestTextEncoderDecoderAndBase64(t *testing.T) {
	expect(t, `
const enc = new TextEncoder()
console.log(enc.encode("é€😀"), enc.encode(), enc.encoding)
const dec = new TextDecoder()
console.log(dec.decode(new Uint8Array([0xe2, 0x82, 0xac])), dec.decode(new Uint8Array([0xef, 0xbb, 0xbf, 0x61])).length)
console.log(JSON.stringify(dec.decode(new Uint8Array([0x61, 0xff, 0x62, 0xe2, 0x82, 0x63, 0xf0, 0x9f]))))
console.log(new TextDecoder("utf-8", { ignoreBOM: true }).decode(new Uint8Array([0xef, 0xbb, 0xbf, 0x61])).length)
const strict = new TextDecoder("utf-8", { fatal: true })
console.log(strict.fatal, strict.decode(new Uint8Array([0x68, 0x69])))
try { strict.decode(new Uint8Array([0x68, 0xc0])) } catch (e) { console.log(e.name, e.message) }
try { new TextDecoder("latin2") } catch (e) { console.log(e.name, e.message) }
console.log(btoa("Hello, World!"), btoa(""), btoa("ÿ\u0000"), atob("SGVsbG8sIFdvcmxkIQ=="), atob(" SGVs bG8 "), atob("//8=").length)
try { btoa("€") } catch (e) { console.log(e.name, e.message) }
try { atob("a") } catch (e) { console.log(e.name, e.message) }
try { atob("a$bc") } catch (e) { console.log(e.name) }
`, "Uint8Array(9) [ 195, 169, 226, 130, 172, 240, 159, 152, 128 ] Uint8Array(0) [] utf-8\n"+
		"€ 1\n\"a\ufffdb\ufffdc\ufffd\"\n2\n"+
		"true hi\nTypeError The encoded data was not valid for encoding utf-8\n"+
		"RangeError The \"latin2\" encoding is not supported\n"+
		"SGVsbG8sIFdvcmxkIQ==  /wA= Hello, World! Hello 2\n"+
		"InvalidCharacterError Invalid character\n"+
		"InvalidCharacterError The string to be decoded is not correctly encoded.\nInvalidCharacterError\n")
}

// Byte buffers are heap values: they are accounted, collected when dead and
// kept alive by every root, so a collection between uses never corrupts one.
func TestBytesSurviveAggressiveGC(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "t.tsv")
	os.WriteFile(file, []byte(`
const keep = Buffer.from("keep me")
const view = keep.subarray(0, 4)
let total = 0
for (let i = 0; i < 2000; i++) {
  const tmp = Buffer.alloc(1000, i)
  tmp[0] = 1
  total += tmp.length + new Uint8Array(100).length
}
console.log(keep.toString(), view.toString(), total)
`), 0o644)
	p, err := compiler.BuildFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	var stats vm.GCStats
	err = vm.RunWith(p, &out, &out, vm.Options{Clock: vm.NewVirtualClock(), Host: &vm.Host{},
		Start: func(m *vm.Machine) { m.SetGCThreshold(4096) }, Stats: func(s vm.GCStats) { stats = s }})
	if err != nil || out.String() != "keep me keep 2200000\n" {
		t.Fatalf("err %v out %q", err, out.String())
	}
	if stats.Collections < 10 || stats.Freed < 3000 {
		t.Errorf("buffers were not collected: %+v", stats)
	}
	if stats.Peak > 200_000 {
		t.Errorf("dead buffers were not released: peak %d bytes", stats.Peak)
	}
}

func TestBytesRespectTheMemoryLimit(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "t.tsv")
	os.WriteFile(file, []byte("try { new Uint8Array(10000000) } catch (e) { console.log(e.name, e.message) }\n"), 0o644)
	p, err := compiler.BuildFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	err = vm.RunWith(p, &out, &out, vm.Options{Clock: vm.NewVirtualClock(), Host: &vm.Host{}, MemoryLimit: 1 << 20})
	if err != nil || out.String() != "RangeError Bytes.alloc: out of memory\n" {
		t.Errorf("err %v out %q", err, out.String())
	}
}

func TestJSONStringifyOfBytesAndSubclass(t *testing.T) {
	expect(t, `
class X extends Uint8Array {}
class Y extends Uint8Array { constructor() { super(2) } }
console.log(JSON.stringify(Buffer.from("hi")))
console.log(JSON.stringify({ u: new Uint8Array([1]) }))
console.log(new X(3), new Y())
`, `{"type":"Buffer","data":[104,105]}
{"u":{"0":1}}
X(3) [ 0, 0, 0 ] Y(2) [ 0, 0 ]
`)
}
