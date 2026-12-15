package vm

import (
	"math/big"
	"testing"
)

func TestIndexOfBytesFollowsNode(t *testing.T) {
	h := []byte("this buffer is a buffer")
	cases := []struct {
		needle  string
		off     float64
		forward bool
		want    int
	}{
		{"buffer", 0, true, 5}, {"buffer", 6, true, 17}, {"buffer", 100, true, -1},
		{"buffer", 23, false, 17}, {"buffer", 5, false, 5}, {"buffer", 4, false, -1},
		{"b", -5, false, 17}, {"b", -5, true, -1}, {"b", -100, true, 5}, {"b", -100, false, -1},
		{"", 2, true, 2}, {"", 100, true, 23}, {"", -100, true, 0}, {"", 23, false, 23},
	}
	for _, c := range cases {
		if got := indexOfBytes(h, []byte(c.needle), c.off, c.forward); got != c.want {
			t.Errorf("indexOf(%q, %v, fwd=%v) = %d, want %d", c.needle, c.off, c.forward, got, c.want)
		}
	}
}

func TestUTF16LERoundTrip(t *testing.T) {
	for _, s := range []string{"", "hi€", "😀 ok"} {
		if got := decodeBytes(encodeString(s, encUTF16LE), encUTF16LE); got != s {
			t.Errorf("utf16le round trip of %q gave %q", s, got)
		}
	}
	if got := decodeBytes([]byte{0x68, 0, 0x69}, encUTF16LE); got != "h" {
		t.Errorf("odd tail: %q", got)
	}
}

func TestPutGetUint(t *testing.T) {
	for _, le := range []bool{true, false} {
		b := make([]byte, 6)
		putUint(b, 0x1234567890ab, 6, le)
		if got := getUint(b, 6, le); got != 0x1234567890ab {
			t.Errorf("le=%v: %x", le, got)
		}
	}
}

func TestRangeMessages(t *testing.T) {
	if got := sepDigits("-9223372036854775808"); got != "-9_223_372_036_854_775_808" {
		t.Errorf("sepDigits: %s", got)
	}
	if err := checkIntRange(256, 1, false); err == nil || err.Error() != `The value of "value" is out of range. It must be >= 0 and <= 255. Received 256` {
		t.Errorf("uint8: %v", err)
	}
	if err := checkIntRange(-128, 1, true); err != nil {
		t.Errorf("int8 min: %v", err)
	}
	if err := checkBigRange(new(big.Int).Lsh(big.NewInt(1), 64), false); err == nil {
		t.Error("2n**64n must be out of range for uint64")
	}
	if _, err := checkOffset(5, 8, 4); err == nil || err.Error() != `The value of "offset" is out of range. It must be >= 0 and <= 4. Received 5` {
		t.Errorf("offset: %v", err)
	}
}
