package vm_test

import "testing"

// Expected values are what Node's WHATWG URL prints.
func TestURLParsing(t *testing.T) {
	expect(t, `
const u = new URL("HTTPS://user:pa ss@Example.COM:443/a/./b/../c d?x=1&y=a b#frag ment")
console.log(u.href)
console.log(u.protocol, u.username, u.password, u.host, u.hostname, JSON.stringify(u.port), u.origin)
console.log(u.pathname, u.search, u.hash)
const v = new URL("http://localhost:8080/p?q=1")
console.log(v.host, v.hostname, v.port, v.origin, new URL("http://a.com").pathname, new URL("http://a.com").href)
console.log(new URL("HTTP://A.com:80").href, new URL("ws://h:81/").port, new URL("http://[::1]:3000/x").host)
console.log(new URL("file:///etc/hosts").pathname, new URL("file:///etc/hosts").origin, new URL("mailto:a@b.c").pathname, new URL("data:text/plain,hi").href)
console.log(new URL("http://a.com/%7Efoo/%zz?a=%41 b#c").href)
console.log(new URL("http://a.com\\b\\c").href, new URL("  http://a.com/x \n").href)
for (const bad of ["nope", "http://", "http://a b/", "http://a.com:99999/", "http://a.com:x/", "", "/rel"]) {
  try { new URL(bad); console.log("ok", bad) } catch (e) { console.log(e.name + ": " + e.message) }
}
console.log(URL.canParse("x:y"), URL.canParse("nope"), URL.canParse("/p", "http://a.com"), JSON.stringify(new URL("http://a.com/").toJSON()))
`, "https://user:pa%20ss@example.com/a/c%20d?x=1&y=a%20b#frag%20ment\n"+
		"https: user pa%20ss example.com example.com \"\" https://example.com\n"+
		"/a/c%20d ?x=1&y=a%20b #frag%20ment\n"+
		"localhost:8080 localhost 8080 http://localhost:8080 / http://a.com/\n"+
		"http://a.com/ 81 [::1]:3000\n"+
		"/etc/hosts null a@b.c data:text/plain,hi\n"+
		"http://a.com/%7Efoo/%zz?a=%41%20b#c\n"+
		"http://a.com/b/c http://a.com/x\n"+
		"TypeError: Invalid URL: 'nope'\nTypeError: Invalid URL: 'http://'\nTypeError: Invalid URL: 'http://a b/'\n"+
		"TypeError: Invalid URL: 'http://a.com:99999/'\nTypeError: Invalid URL: 'http://a.com:x/'\nTypeError: Invalid URL: ''\nTypeError: Invalid URL: '/rel'\n"+
		"true false true \"http://a.com/\"\n")
}

func TestURLRelativeResolution(t *testing.T) {
	expect(t, `
const base = "http://a.com/b/c/d;p?q#f"
for (const r of ["g", "./g", "g/", "/g", "//g", "?y", "g?y", "#s", "g#s", "", ".", "./", "..", "../", "../g", "../..", "../../g", "../../../g", "g/../h", "./g/.", "g;x=1/../y"]) {
  console.log(r + " -> " + new URL(r, base).href)
}
console.log(new URL("https://b.org/x", "http://a.com").href, new URL("http:g", "http://a.com/b/c").href)
try { new URL("g", "nope") } catch (e) { console.log(e.name) }
`, "g -> http://a.com/b/c/g\n./g -> http://a.com/b/c/g\ng/ -> http://a.com/b/c/g/\n/g -> http://a.com/g\n//g -> http://g/\n"+
		"?y -> http://a.com/b/c/d;p?y\ng?y -> http://a.com/b/c/g?y\n#s -> http://a.com/b/c/d;p?q#s\ng#s -> http://a.com/b/c/g#s\n"+
		" -> http://a.com/b/c/d;p?q\n. -> http://a.com/b/c/\n./ -> http://a.com/b/c/\n.. -> http://a.com/b/\n../ -> http://a.com/b/\n"+
		"../g -> http://a.com/b/g\n../.. -> http://a.com/\n../../g -> http://a.com/g\n../../../g -> http://a.com/g\n"+
		"g/../h -> http://a.com/b/c/h\n./g/. -> http://a.com/b/c/g/\ng;x=1/../y -> http://a.com/b/c/y\n"+
		"https://b.org/x http://a.com/b/g\nTypeError\n")
}

func TestURLSearchParams(t *testing.T) {
	expect(t, `
const p = new URLSearchParams("?a=1&b=%20x+y&a=3&flag&=empty&c=%E2%82%AC")
console.log(p.get("a"), p.getAll("a"), p.get("b"), JSON.stringify(p.get("flag")), p.get("nope"), p.has("flag"), p.has("zzz"), p.get("c"), p.size)
console.log(p.toString())
p.set("a", "9")
p.append("d", "é&=#")
p.delete("flag")
console.log(p.toString(), p.size)
for (const e of p) { console.log(e[0] + "=" + e[1]) }
console.log(p.keys(), p.values())
const pairs: [string, string][] = [["y", "2 3"], ["x", "1"]]
const q = new URLSearchParams(pairs)
q.sort()
console.log(q.toString(), new URLSearchParams("").toString(), new URLSearchParams("b=2&a=1&b=1&a=0").toString())
const s = new URLSearchParams("b=2&a=1&c=0&a=0")
s.sort()
console.log(s.toString())
const u = new URL("http://a.com/p?x=1#h")
u.searchParams.set("x", "a b")
u.searchParams.append("y", "2")
console.log(u.href, u.search, u.hash)
u.searchParams.delete("x")
u.searchParams.delete("y")
console.log(u.href, JSON.stringify(u.search))
const w = new URL("http://a.com/?k=v")
let n = 0
w.searchParams.forEach((value, key) => { n += value.length + key.length })
console.log(n, w.searchParams.get("k"))
`, "1 [ '1', '3' ]  x y \"\" null true false € 6\n"+
		"a=1&b=+x+y&a=3&flag=&=empty&c=%E2%82%AC\n"+
		"a=9&b=+x+y&=empty&c=%E2%82%AC&d=%C3%A9%26%3D%23 5\n"+
		"a=9\nb= x y\n=empty\nc=€\nd=é&=#\n[ 'a', 'b', '', 'c', 'd' ] [ '9', ' x y', 'empty', '€', 'é&=#' ]\n"+
		"x=1&y=2+3  b=2&a=1&b=1&a=0\n"+
		"a=1&a=0&b=2&c=0\n"+
		"http://a.com/p?x=a+b&y=2#h ?x=a+b&y=2 #h\n"+
		"http://a.com/p#h \"\"\n"+
		"2 v\n")
}
