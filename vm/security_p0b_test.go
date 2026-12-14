package vm_test

import (
	"testing"
	"time"
)

// JSON.parse of an object with 100k distinct keys was O(n^2) (9 s for 1 MB);
// duplicates keep the last value in the first position, with or without the
// index map that kicks in after 8 keys.
func TestJSONParseManyKeysIsLinear(t *testing.T) {
	src := `const parts: string[] = []
for (let i = 0; i < 100000; i++) { parts.push("\"k" + String(i) + "\":" + String(i)) }
const o = JSON.stringify(JSON.parse("{" + parts.join(",") + ",\"k5\":\"last\"}"))
console.log(o.length, o.indexOf("\"k5\":\"last\""), o.indexOf("\"k5\":5"))
console.log(JSON.stringify(JSON.parse("{\"a\":1,\"b\":2,\"a\":3}")))
console.log(JSON.stringify(JSON.parse("{\"a\":1,\"b\":2,\"c\":3,\"d\":4,\"e\":5,\"f\":6,\"g\":7,\"h\":8,\"i\":9,\"j\":10,\"b\":\"x\",\"j\":0}")))
`
	start := time.Now()
	expect(t, src, "1477786 36 -1\n{\"a\":3,\"b\":2}\n{\"a\":1,\"b\":\"x\",\"c\":3,\"d\":4,\"e\":5,\"f\":6,\"g\":7,\"h\":8,\"i\":9,\"j\":0}\n")
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("took %v", d)
	}
}
