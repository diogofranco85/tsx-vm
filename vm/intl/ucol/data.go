package ucol

import (
	"bytes"
	"compress/gzip"
	_ "embed" // data.bin.gz
	"encoding/binary"
	"io"
	"strings"
	"sync"

	"golang.org/x/text/language"
)

//go:generate sh -c "go build -o /tmp/gc ../gen/collate.go && /tmp/gc $(go list -m -f '{{.Dir}}' golang.org/x/text)/collate/tables.go data.bin.gz"

//go:embed data.bin.gz
var dataGz []byte

// tables are the arrays of x/text's tables.go, decoded on first use.
var tables struct {
	once                     sync.Once
	tags                     []language.Tag
	varTop                   uint32
	locales                  []uint32 // lookupOffset, valuesOffset per locale
	expand, contract, values []uint32
	lookup                   []uint16
	ct                       ContractTrieSet
}

func load() {
	z, err := gzip.NewReader(bytes.NewReader(dataGz))
	if err != nil {
		panic(err)
	}
	raw, err := io.ReadAll(z)
	if err != nil {
		panic(err)
	}
	t := &tables
	nl := bytes.IndexByte(raw, '\n')
	for _, id := range strings.Split(string(raw[:nl]), ",") {
		t.tags = append(t.tags, language.Raw.MustParse(id))
	}
	raw = raw[nl+1:]
	t.varTop = binary.LittleEndian.Uint32(raw)
	raw = raw[4:]
	next := func(width int) (int, []byte) {
		n := int(binary.LittleEndian.Uint32(raw))
		b := raw[4 : 4+n*width]
		raw = raw[4+n*width:]
		return n, b
	}
	u32 := func() []uint32 {
		n, b := next(4)
		out := make([]uint32, n)
		for i := range out {
			out[i] = uint32(b[i]) | uint32(b[n+i])<<8 | uint32(b[2*n+i])<<16 | uint32(b[3*n+i])<<24
		}
		return out
	}
	t.locales = u32()
	t.expand, t.contract, t.values = u32(), u32(), u32()
	n, b := next(2)
	t.lookup = make([]uint16, n)
	for i := range t.lookup {
		t.lookup[i] = uint16(b[i]) | uint16(b[n+i])<<8
	}
	n, b = next(1)
	t.ct = make(ContractTrieSet, n/4)
	for i := range t.ct {
		t.ct[i].L, t.ct[i].H, t.ct[i].N, t.ct[i].I = b[4*i], b[4*i+1], b[4*i+2], b[4*i+3]
	}
}

// tableFor is the weight table of the locale closest to t (x/text's collate.New).
func tableFor(t language.Tag) *Table {
	tables.once.Do(load)
	i := MatchLang(t, tables.tags)
	lo, vo := tables.locales[2*i], tables.locales[2*i+1]
	return &Table{
		Index: Trie{
			Index0:  tables.lookup[blockSize*lo:],
			Values0: tables.values[blockSize*vo:],
			Index:   tables.lookup,
			Values:  tables.values,
		},
		ExpandElem:     tables.expand,
		ContractTries:  tables.ct,
		ContractElem:   tables.contract,
		MaxContractLen: 18,
		VariableTop:    tables.varTop,
	}
}

// Supported lists the base languages that have a tailoring.
func Supported() []language.Tag {
	tables.once.Do(load)
	return append([]language.Tag(nil), tables.tags...)
}
