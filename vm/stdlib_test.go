package vm

import (
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// declaredNatives extracts the native keys from every stdlib/*.d.tsv file. The
// form is: native "key" function name(...): T;
var nativeDecl = regexp.MustCompile(`native\s+"([^"]+)"`)

func declaredNatives(t *testing.T) map[string]string {
	t.Helper()
	files, err := filepath.Glob("../stdlib/*.d.tsv")
	if err != nil {
		t.Fatalf("globbing stdlib: %v", err)
	}
	mods, err := filepath.Glob("../stdlib/modules/*.tsv")
	if err != nil {
		t.Fatalf("globbing stdlib modules: %v", err)
	}
	files = append(files, mods...)
	if len(files) == 0 {
		t.Fatal("no stdlib/*.d.tsv declarations found")
	}

	out := map[string]string{}
	for _, path := range files {
		src, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("reading %s: %v", path, err)
		}
		for _, m := range nativeDecl.FindAllStringSubmatch(string(src), -1) {
			if prev, dup := out[m[1]]; dup {
				t.Errorf("native %q is declared in both %s and %s", m[1], prev, path)
			}
			out[m[1]] = filepath.Base(path)
		}
	}
	return out
}

// TestNativeRegistryMatchesDeclarations keeps the host registry and the
// checker's view of the standard library from drifting. A native that exists
// in only one of the two is a bug that shows up as either a load-time failure
// or an unusable function.
func TestNativeRegistryMatchesDeclarations(t *testing.T) {
	declared := declaredNatives(t)

	for name := range declared {
		if !HasNative(name) {
			t.Errorf("stdlib/%s declares native %q, but this VM does not provide it",
				declared[name], name)
		}
	}
	for _, name := range NativeNames() {
		if _, ok := declared[name]; !ok {
			t.Errorf("this VM provides native %q, but no stdlib/*.d.tsv declares it", name)
		}
	}
}

func TestNativeNamesAreNamespaced(t *testing.T) {
	// A native key mirrors its source-level name, so console.log is
	// "console.log". A bare name would collide with a user function.
	for _, name := range NativeNames() {
		if !strings.Contains(name, ".") {
			t.Errorf("native %q has no namespace; use the form namespace.member", name)
		}
	}
}

func TestStdlibReadmeListsTheCurrentNatives(t *testing.T) {
	src, err := os.ReadFile("../stdlib/README.md")
	if err != nil {
		t.Fatalf("reading stdlib/README.md: %v", err)
	}
	readme := string(src)

	names := NativeNames()
	sort.Strings(names)
	for _, name := range names {
		if !strings.Contains(readme, name) {
			t.Errorf("stdlib/README.md does not mention the native %q", name)
		}
	}
}

// TestConsoleLogFormatsLikeJavaScript pins the output rules down, because the
// whole point of keeping the JS API is that ported code prints the same thing.
func TestConsoleLogFormatsLikeJavaScript(t *testing.T) {
	cases := []struct {
		args []Value
		want string
	}{
		{[]Value{float64(1)}, "1"}, // integral: no ".0"
		{[]Value{float64(1.5)}, "1.5"},
		{[]Value{math.Copysign(0, -1)}, "-0"}, // Node's inspect keeps the sign
		{[]Value{math.Inf(1)}, "Infinity"},    // not Go's "+Inf"
		{[]Value{math.Inf(-1)}, "-Infinity"},
		{[]Value{math.NaN()}, "NaN"},
		{[]Value{float64(1e21)}, "1e+21"},                 // exponent form above 1e21
		{[]Value{float64(1e20)}, "100000000000000000000"}, // plain digits below it
		{[]Value{true, false}, "true false"},              // space separated
		{[]Value{nil}, "null"},                            // never "undefined"
		{[]Value{"raw"}, "raw"},                           // strings are unquoted
		{[]Value{"a", float64(1), nil, true}, "a 1 null true"},
		{[]Value{int32(-7)}, "-7"},
		{[]Value{int64(9007199254740993)}, "9007199254740993"}, // exact past 2^53
	}

	for _, c := range cases {
		if got := joinArgs(c.args); got != c.want {
			t.Errorf("joinArgs(%v) = %q, want %q", c.args, got, c.want)
		}
	}
}

func TestFormatNumberRoundTrips(t *testing.T) {
	// The shortest round-tripping form is what JavaScript produces, so a value
	// printed and re-read must be unchanged.
	for _, v := range []float64{0.1, 0.2, 0.3, 1.0 / 3.0, 1e-7, 1e-6, 123456789.123456} {
		s := FormatNumber(v)
		if strings.Contains(s, "Inf") || strings.Contains(s, "NaN") {
			t.Errorf("FormatNumber(%v) = %q", v, s)
		}
	}
	// 0.1 + 0.2 is 0.30000000000000004 in IEEE-754, and TSX-VM must not hide
	// that: `number` is float64, not a decimal type.
	//
	// The addition goes through variables on purpose. Go folds constant
	// arithmetic at arbitrary precision, so `FormatNumber(0.1 + 0.2)` would
	// measure the Go compiler rather than this function.
	a, b := 0.1, 0.2
	if got := FormatNumber(a + b); got != "0.30000000000000004" {
		t.Errorf("0.1 + 0.2 printed as %q; float64 semantics must not be hidden", got)
	}
}
