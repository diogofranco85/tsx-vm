package main

import (
	"testing"

	"github.com/diogofranco85/tsx-vm/vm"
)

func TestGrowsOnlyWhenAKindGainsAccess(t *testing.T) {
	r := func(p vm.Permissions) *resolved { return &resolved{perms: p} }
	cases := []struct {
		name      string
		old, next vm.Permissions
		want      bool
	}{
		{"same", vm.Permissions{Read: []string{"/a"}}, vm.Permissions{Read: []string{"/a"}}, false},
		{"shrinks", vm.Permissions{Read: []string{"/a", "/b"}, Env: []string{""}}, vm.Permissions{Read: []string{"/a"}}, false},
		{"new scope", vm.Permissions{Read: []string{"/a"}}, vm.Permissions{Read: []string{"/a", "/b"}}, true},
		{"new kind", vm.Permissions{Read: []string{"/a"}}, vm.Permissions{Read: []string{"/a"}, Net: []string{"x.com"}}, true},
		{"to all", vm.Permissions{Read: []string{"/a"}}, vm.Permissions{All: true}, true},
		{"from all", vm.Permissions{All: true}, vm.Permissions{Net: []string{"x.com"}}, false},
	}
	for _, c := range cases {
		if got := grows(r(c.old), r(c.next)); got != c.want {
			t.Errorf("%s: grows = %v", c.name, got)
		}
	}
}
