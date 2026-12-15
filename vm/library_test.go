package vm

import (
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
