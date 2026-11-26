package vm

import (
	"encoding/hex"
	"testing"
)

// Argon2id known answers at the primitive level (the reference implementation vectors).
func TestArgon2idKnownAnswers(t *testing.T) {
	// The RFC vector also uses a secret and associated data, which the
	// password API does not expose, so the primitive is checked against the
	// vectors of golang.org/x/crypto (generated from the reference
	// implementation) with the plain password/salt form.
	cases := []struct {
		t, mem uint32
		p      uint8
		want   string
	}{
		{1, 64, 1, "655ad15eac652dc59f7170a7332bf49b8469be1fdb9c28bb"},
		{2, 64, 1, "068d62b26455936aa6ebe60060b0a65870dbfa3ddf8d41f7"},
	}
	for _, c := range cases {
		got := hex.EncodeToString(argon2idRaw([]byte("password"), []byte("somesalt"), c.t, c.mem, c.p, 24))
		if got != c.want {
			t.Errorf("t=%d m=%d p=%d: got %s want %s", c.t, c.mem, c.p, got, c.want)
		}
	}
}
