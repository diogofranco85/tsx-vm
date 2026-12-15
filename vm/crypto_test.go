package vm_test

import (
	"strings"
	"testing"
)

func TestHashesAndHMACKnownAnswers(t *testing.T) {
	expect(t, `
import * as crypto from "tsv:crypto"
console.log(crypto.createHash("sha256").update("abc").digest("hex"))
console.log(crypto.createHash("sha256").update("").digest("hex"))
console.log(crypto.createHash("sha1").update("abc").digest("hex"))
console.log(crypto.createHash("md5").update("abc").digest("hex"))
console.log(crypto.createHash("sha512").update("abc").digest("hex"))
console.log(crypto.createHash("sha256").update("a").update(Buffer.from("bc")).digest("base64"))
console.log(crypto.createHash("sha1").update("abc").digest())
// RFC 4231 test cases 1, 2 and 4
console.log(crypto.createHmac("sha256", Buffer.from("0b0b0b0b0b0b0b0b0b0b0b0b0b0b0b0b0b0b0b0b", "hex")).update("Hi There").digest("hex"))
console.log(crypto.createHmac("sha256", "Jefe").update("what do ya want for nothing?").digest("hex"))
console.log(crypto.createHmac("sha512", "Jefe").update("what do ya want for nothing?").digest("hex"))
console.log(crypto.createHmac("sha256", Buffer.from("0102030405060708090a0b0c0d0e0f10111213141516171819", "hex")).update(Buffer.alloc(50, 0xcd)).digest("hex"))
const h = crypto.createHash("sha256")
h.digest()
try { h.update("x") } catch (e) { console.log(e.message) }
try { crypto.createHash("whirlpool") } catch (e) { console.log(e.message) }
`, "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad\n"+
		"e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855\n"+
		"a9993e364706816aba3e25717850c26c9cd0d89d\n"+
		"900150983cd24fb0d6963f7d28e17f72\n"+
		"ddaf35a193617abacc417349ae20413112e6fa4e89a97ea20a9eeee64b55d39a2192992a274fc1a836ba3c23a3feebbd454d4423643ce80e2a9ac94fa54ca49f\n"+
		"ungWv48Bz+pBQUDeXa4iI7ADYaOWF3qctBD/YfIAFa0=\n"+
		"<Buffer a9 99 3e 36 47 06 81 6a ba 3e 25 71 78 50 c2 6c 9c d0 d8 9d>\n"+
		"b0344c61d8db38535ca8afceaf0bf12b881dc200c9833da726e9376c2e32cff7\n"+
		"5bdcc146bf60754e6a042426089575c75a003f089d2739839dec58b964ec3843\n"+
		"164b7a7bfcf819e2e395fbe73b56e0a387bd64222e831fd610270cd7ea2505549758bf75c05a994a6d034f65f8f0e6fdcaeab1a34d4a6b4b636e070a38bce737\n"+
		"82558a389a443c0ea4cc819899f2083a85f0faa3e578f8077a2e3ff46729665b\n"+
		"Digest already called\nDigest method not supported: whirlpool\n")
}

func TestRandomAndPasswordHashing(t *testing.T) {
	expect(t, `
import * as crypto from "tsv:crypto"
const id = crypto.randomUUID()
console.log(id.length, id.charAt(14), "89ab".includes(id.charAt(19)), id !== crypto.randomUUID())
console.log(crypto.randomBytes(16).length, crypto.randomBytes(0).length)
let ok = true
for (let i = 0; i < 200; i++) { const n = crypto.randomInt(-3, 3); if (n < -3 || n >= 3 || n !== Math.floor(n)) { ok = false } }
console.log(ok, crypto.randomInt(7, 8))
try { crypto.randomInt(3, 3) } catch (e) { console.log(e.name) }
const u = new Uint8Array(8)
console.log(crypto.getRandomValues(u) === u, crypto.timingSafeEqual(Buffer.from("ab"), Buffer.from("ab")), crypto.timingSafeEqual(Buffer.from("ab"), Buffer.from("ac")))
try { crypto.timingSafeEqual(Buffer.from("a"), Buffer.from("ab")) } catch (e) { console.log(e.name) }
console.log(crypto.randomUUID().length)
async function main(): Promise<void> {
  const h = await crypto.hashPassword("correct horse")
  const parts = h.split("$")
  console.log(parts.length, parts[1], parts[2], parts[3], parts[4].length, parts[5].length)
  console.log(await crypto.verifyPassword("correct horse", h), await crypto.verifyPassword("wrong", h))
  console.log(await crypto.hashPassword("correct horse") !== h)
  // a hash made elsewhere (the x/crypto reference vector: password "password", salt "somesalt", t=1, m=64, p=1, 24 bytes)
  console.log(await crypto.verifyPassword("password", "$argon2id$v=19$m=64,t=1,p=1$c29tZXNhbHQ$ZVrRXqxlLcWfcXCnMyv0m4Rpvh/bnCi7"))
  for (const bad of ["", "nope", "$argon2i$v=19$m=64,t=1,p=1$c29tZXNhbHQ$AAAA", "$argon2id$v=18$m=64,t=1,p=1$c29tZXNhbHQ$AAAAAAAA", "$argon2id$v=19$m=x,t=1,p=1$c29tZXNhbHQ$AAAAAAAA", "$argon2id$v=19$m=64,t=1$c29tZXNhbHQ$AAAAAAAA", "$argon2id$v=19$m=64,t=1,p=1$c29tZXNhbHQ"]) {
    try { await crypto.verifyPassword("x", bad); console.log("accepted", bad) } catch (e) { console.log(e.message) }
  }
  try { await crypto.verifyPassword("x", "$argon2id$v=19$m=99999999,t=1,p=1$c29tZXNhbHQ$AAAAAAAA", { maxMemory: 1e15 }) } catch (e) { console.log(e.message.startsWith("Malformed password hash: argon2:")) }
  try { await crypto.verifyPassword("x", "$argon2id$v=19$m=64,t=02,p=1$c29tZXNhbHQ$AAAAAAAA") } catch (e) { console.log(e.message) }
}
main()
`, "36 4 true true\n16 0\ntrue 7\nRangeError\ntrue true false\nRangeError\n36\n"+
		"6 argon2id v=19 m=19456,t=2,p=1 22 43\ntrue false\ntrue\ntrue\n"+
		strings.Repeat("", 0)+
		"Malformed password hash: not an argon2id PHC string\n"+
		"Malformed password hash: not an argon2id PHC string\n"+
		"Malformed password hash: not an argon2id PHC string\n"+
		"Malformed password hash: unsupported argon2 version\n"+
		"Malformed password hash: bad m\n"+
		"Malformed password hash: expected m, t and p\n"+
		"Malformed password hash: not an argon2id PHC string\n"+
		"true\nMalformed password hash: bad t\n")
}
