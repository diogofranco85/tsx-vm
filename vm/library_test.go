package vm

import (
	"bytes"
	"crypto/sha256"
	"strings"
	"testing"
)

func tinyLibrary() *Library {
	p := &Program{Functions: []*Function{{Name: "<module>", Code: []byte{byte(OpRet)}}}}
	return &Library{Name: "tiny", Std: []string{"map"}, Decl: "export declare function f(): void;\n", IR: "export function g<T>(x: T): T { return x }",
		Funcs: []LibRef{{Name: "f", Index: 0}}, Classes: nil, Prog: p}
}

func TestLibraryRoundTrip(t *testing.T) {
	data, err := tinyLibrary().Marshal()
	if err != nil {
		t.Fatal(err)
	}
	got, err := UnmarshalLibrary(data)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "tiny" || got.Std[0] != "map" || got.Decl != tinyLibrary().Decl || got.IR != tinyLibrary().IR ||
		len(got.Funcs) != 1 || got.Funcs[0].Name != "f" || len(got.Prog.Functions) != 1 || got.Checksum == "" {
		t.Errorf("round trip = %+v", got)
	}
	if out := got.Disassemble(); !strings.Contains(out, "export declare function f") || !strings.Contains(out, "function <module>") {
		t.Errorf("disassembly lacks the declarations or the program:\n%s", out)
	}
}

func TestLibraryRefusesWhatIsNotOne(t *testing.T) {
	data, _ := tinyLibrary().Marshal()
	flip := func(i int) []byte { d := append([]byte(nil), data...); d[i] ^= 0xff; return d }
	cases := []struct {
		name string
		data []byte
		want string
	}{
		{"truncated", data[:5], "too short"},
		{"a .tsvc", append([]byte{0, 0x54, 0x53, 0x56, 11, 0}, make([]byte, 40)...), "not a .tsvl"},
		{"a flipped byte of the body", flip(len(data) / 2), "checksum mismatch"},
		{"a flipped byte of the trailer", flip(len(data) - 1), "checksum mismatch"},
		{"a newer version", func() []byte { d := append([]byte(nil), data...); d[4] = 9; return d }(), "unsupported .tsvl version"},
	}
	for _, tc := range cases {
		if _, err := UnmarshalLibrary(tc.data); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: error = %v, want %q", tc.name, err, tc.want)
		}
	}
	bad := tinyLibrary()
	bad.Funcs = []LibRef{{Name: "f", Index: 7}}
	if d, err := bad.Marshal(); err != nil {
		t.Fatal(err)
	} else if _, err := UnmarshalLibrary(d); err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Errorf("an export of a missing function: %v", err)
	}
}

// unitLibrary has a stub of each kind: function 1, type 1 and global 1 belong
// to the unit "b"; function 2 is a copy.
func unitLibrary() *Library {
	p := &Program{
		Functions: []*Function{
			{Name: "$init", Code: []byte{byte(OpRet)}},
			{Name: "g"}, // Marshal gives it the stub body
			{Name: "Box<number>.get", Code: []byte{byte(OpPushNull), byte(OpPop), byte(OpRet)}},
		},
		Types:       []TypeInfo{{Name: "<none>"}, {Kind: TypeClass, Name: "B", Stub: "b"}},
		Globals:     []string{"a:x", "b:y"},
		GlobalTypes: []uint32{0, 0},
	}
	return &Library{Name: "a", Prog: p, Init: 0,
		Foreign: []ForeignRef{{ForeignFunc, 1, "b", "b:g", ""}, {ForeignType, 1, "b", "b:B", "d1"}, {ForeignGlobal, 1, "b", "b:y", ""}},
		Copies:  []ForeignRef{{Kind: ForeignFunc, Index: 2, Key: "a:Box<number>.get"}},
		IRItems: []IRItem{{Line: 7, Col: 3, Text: "function id<T>(x: T): T { return x }"}}}
}

func TestUnitLibraryRoundTrip(t *testing.T) {
	data, err := unitLibrary().Marshal()
	if err != nil {
		t.Fatal(err)
	}
	got, err := UnmarshalLibrary(data)
	if err != nil {
		t.Fatal(err)
	}
	if got.Version != LibVersion || got.Init != 0 || len(got.Foreign) != 3 || got.Foreign[2] != (ForeignRef{ForeignGlobal, 1, "b", "b:y", ""}) ||
		len(got.Copies) != 1 || got.Copies[0].Key != "a:Box<number>.get" || got.IRItems[0] != (IRItem{7, 3, "function id<T>(x: T): T { return x }"}) {
		t.Errorf("round trip = %+v", got)
	}
	if got.Prog.Functions[1].Stub != "b" || got.Prog.Types[1].Stub != "b" || len(got.Prog.GlobalStubs) != 1 ||
		got.Prog.GlobalStubs[0] != (GlobalStub{Index: 1, Lib: "b", Name: "b:y"}) || got.Prog.Functions[0].Stub != "" {
		t.Errorf("stubs were not restored: %+v", got.Prog.GlobalStubs)
	}
	if out := got.Disassemble(); !strings.Contains(out, "function 1 -> b b:g") || !strings.Contains(out, "global 1 -> b b:y") ||
		!strings.Contains(out, "type 1 -> b b:B") || !strings.Contains(out, "init: function 0") || !strings.Contains(out, "7:3 function id<T>") {
		t.Errorf("disassembly lacks the unit sections:\n%s", out)
	}
	if again, err := got.Marshal(); err != nil || !bytes.Equal(again, data) {
		t.Errorf("marshalling what was read changed the bytes (%v)", err)
	}
}

// resealLib rewrites the checksum after a test edited the body.
func resealLib(body []byte) []byte {
	sum := sha256.Sum256(body)
	return append(body, sum[:]...)
}

func TestUnitLibraryRefusesBadForeign(t *testing.T) {
	data, _ := unitLibrary().Marshal()
	body := data[:len(data)-ChecksumSize]
	pos := bytes.Index(body, []byte("b:g")) // str Key of the first entry
	if pos < 0 {
		t.Fatal("key not found")
	}
	// kind(1) index(4) unit str(4+1) key str(4+3): the index starts 14 bytes
	// before the key text.
	idx := pos - 4 - 4 - 1 - 4
	for _, tc := range []struct {
		name string
		edit func(b []byte)
		want string
	}{
		{"an index out of range", func(b []byte) { b[idx] = 99 }, "does not exist"},
		{"a foreign kind that does not exist", func(b []byte) { b[idx-1] = 9 }, "does not exist"},
		{"a foreign function that is not a stub", func(b []byte) { b[idx] = 2 }, "not a stub"},
	} {
		b := append([]byte(nil), body...)
		tc.edit(b)
		_, err := UnmarshalLibrary(resealLib(b))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: error = %v, want %q", tc.name, err, tc.want)
		}
	}
	bad := unitLibrary()
	bad.Foreign[0].Index = 2 // a real function
	if _, err := bad.Marshal(); err == nil || !strings.Contains(err.Error(), "not a stub") {
		t.Errorf("Marshal of a foreign function with code: %v", err)
	}
	bad = unitLibrary()
	bad.Foreign = append(bad.Foreign, bad.Foreign[0])
	if _, err := bad.Marshal(); err == nil || !strings.Contains(err.Error(), "repeats") {
		t.Errorf("Marshal of a repeated foreign item: %v", err)
	}
	bad = unitLibrary()
	bad.Init = 9
	if _, err := bad.Marshal(); err == nil || !strings.Contains(err.Error(), "init") {
		t.Errorf("Marshal of a missing init: %v", err)
	}
}

// v3 builds a version 3 file (what 55a wrote): a published package keeps
// loading.
func v3(t *testing.T, l *Library) []byte {
	l.Prog.Flags |= FlagLibrary
	img, err := l.Prog.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	w := &writer{}
	w.u32(MagicLib)
	w.u16(3)
	w.str(l.Name)
	w.u32(0)
	w.str(l.Decl)
	w.str(l.IR)
	for range 3 {
		w.u32(0)
	}
	w.u32(0) // generics
	w.bytes(img)
	w.b = append(w.b, 0)
	return resealLib(w.b)
}

func TestLibraryVersion3StillLoads(t *testing.T) {
	got, err := UnmarshalLibrary(v3(t, tinyLibrary()))
	if err != nil {
		t.Fatal(err)
	}
	if got.Version != 3 || got.Init != NoInit || len(got.Foreign) != 0 || len(got.Prog.Functions) != 1 {
		t.Errorf("v3 library = %+v", got)
	}
	if !strings.Contains(got.Disassemble(), "v3 ") {
		t.Error("the disassembly does not say v3")
	}
}
