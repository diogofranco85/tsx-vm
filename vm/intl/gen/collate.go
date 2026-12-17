//go:build ignore

// collate.go writes ucol/data.bin.gz from the tables of golang.org/x/text/collate
// (CLDR 23 root and tailorings, the data Intl.Collator has always used):
//
//	go build -o /tmp/gc gen/collate.go && /tmp/gc $(go list -m -f "{{.Dir}}" golang.org/x/text)/collate/tables.go ucol/data.bin.gz
//
// Layout (gzip of): the locale list, one "lookupOffset valuesOffset" pair per
// locale, then each table as a count and its bytes, one plane per byte.
package main

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
)

var kv = regexp.MustCompile(`(0x[0-9a-fA-F]+|\d+):\s*(0x[0-9a-fA-F]+|\d+)`)
var num = regexp.MustCompile(`0x[0-9a-fA-F]+|\d+`)

func body(src, name string) (int, string) {
	h := "var " + name + " = ["
	i := strings.Index(src, h)
	if i < 0 {
		panic(name)
	}
	n, _ := strconv.Atoi(src[i+len(h) : i+len(h)+strings.Index(src[i+len(h):], "]")])
	j := i + strings.Index(src[i:], "{\n") + 2
	return n, src[j : j+strings.Index(src[j:], "\n}\n")]
}

func lines(b string) []string {
	var out []string
	for _, l := range strings.Split(b, "\n") {
		if c := strings.Index(l, "//"); c >= 0 {
			l = l[:c]
		}
		out = append(out, l)
	}
	return out
}

// array reads a table written as `idx: val` pairs or as a plain list.
func array(src, name string) []uint64 {
	n, b := body(src, name)
	out := make([]uint64, n)
	k := 0
	for _, l := range lines(b) {
		if m := kv.FindAllStringSubmatch(l, -1); len(m) > 0 {
			for _, p := range m {
				a, _ := strconv.ParseUint(p[1], 0, 64)
				v, _ := strconv.ParseUint(p[2], 0, 64)
				out[a] = v
			}
			continue
		}
		for _, p := range num.FindAllString(l, -1) {
			v, _ := strconv.ParseUint(p, 0, 64)
			out[k] = v
			k++
		}
	}
	return out
}

func planes(w *bytes.Buffer, a []uint64, width int) {
	binary.Write(w, binary.LittleEndian, uint32(len(a)))
	for p := 0; p < width; p++ {
		for _, v := range a {
			w.WriteByte(byte(v >> (8 * p)))
		}
	}
}

func main() {
	raw, err := os.ReadFile(os.Args[1])
	if err != nil {
		panic(err)
	}
	src := string(raw)
	var w bytes.Buffer
	m := regexp.MustCompile(`var availableLocales = "([^"]*)"`).FindStringSubmatch(src)
	fmt.Fprintf(&w, "%s\n", m[1])
	vt, _ := strconv.ParseUint(regexp.MustCompile(`const varTop = (0x[0-9a-f]+)`).FindStringSubmatch(src)[1], 0, 32)
	binary.Write(&w, binary.LittleEndian, uint32(vt))
	_, lb := body2(src, "locales", "[...]tableIndex")
	var idx []uint64
	for _, l := range lines(lb) {
		for _, p := range regexp.MustCompile(`Offset: (0x[0-9a-f]+)`).FindAllStringSubmatch(l, -1) {
			v, _ := strconv.ParseUint(p[1], 0, 32)
			idx = append(idx, v)
		}
	}
	planes(&w, idx, 4)
	planes(&w, array(src, "mainExpandElem"), 4)
	planes(&w, array(src, "mainContractElem"), 4)
	planes(&w, array(src, "mainValues"), 4)
	planes(&w, array(src, "mainLookup"), 2)
	_, cb := body(src, "mainCTEntries")
	var ct []uint64
	for _, l := range lines(cb) {
		for _, p := range num.FindAllString(l, -1) {
			v, _ := strconv.ParseUint(p, 0, 32)
			ct = append(ct, v)
		}
	}
	planes(&w, ct, 1)
	var out bytes.Buffer
	z, _ := gzip.NewWriterLevel(&out, gzip.BestCompression)
	z.Write(w.Bytes())
	z.Close()
	os.WriteFile(os.Args[2], out.Bytes(), 0o644)
	fmt.Println(out.Len(), "bytes")
}

func body2(src, name, typ string) (int, string) {
	h := "var " + name + " = " + typ
	i := strings.Index(src, h)
	j := i + strings.Index(src[i:], "{\n") + 2
	return 0, src[j : j+strings.Index(src[j:], "\n}\n")]
}
