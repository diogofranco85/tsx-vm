package vm

import (
	"testing"
	"time"
)

// Security P3: a huge timeout is clamped, never wrapped into a negative or
// tiny Duration that would expire at once.
func TestMsDurClamps(t *testing.T) {
	for _, ms := range []float64{1e300, 1e15, 9.3e12, 1e19} {
		if d := msDur(ms); d < time.Hour*24*365 {
			t.Errorf("msDur(%g) = %v", ms, d)
		}
	}
	if msDur(-1) != 0 || msDur(1500) != 1500*time.Millisecond {
		t.Error("msDur basics")
	}
}
