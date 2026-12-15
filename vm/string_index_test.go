package vm

import (
	"strings"
	"testing"
	"time"
)

func loopCharCodeAt(s string) {
	v := Str(s)
	l, _ := stringNatives["String.length"](nil, []Value{v})
	n := int(asNum(l))
	for i := 0; i < n; i++ {
		stringNatives["String.charCodeAt"](nil, []Value{v, Num(float64(i))})
	}
}

// A loop over a 1 MB string must be linear (it was O(n^2): 63 s for 60 KB of "é").
func TestStringIndexLoopIsLinear(t *testing.T) {
	for name, s := range map[string]string{"ascii": strings.Repeat("a", 1<<20), "utf16": strings.Repeat("é", 1<<19)} {
		start := time.Now()
		loopCharCodeAt(s)
		if d := time.Since(start); d > 2*time.Second {
			t.Errorf("%s: 1 MB charCodeAt loop took %v", name, d)
		}
	}
}

func BenchmarkCharCodeAtLoop(b *testing.B) {
	for name, s := range map[string]string{"ascii": strings.Repeat("a", 1<<20), "utf16": strings.Repeat("é", 1<<19)} {
		b.Run(name, func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				loopCharCodeAt(s)
			}
		})
	}
}
