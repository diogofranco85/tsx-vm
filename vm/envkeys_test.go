package vm_test

import (
	"strings"
	"testing"

	"github.com/diogofranco85/tsx-vm/vm"
)

func envHost(perms vm.Permissions) *vm.Host {
	env := map[string]string{"HOME": "/h", "SECRET": "s", "1X": "odd"}
	return &vm.Host{
		Perms:       perms,
		Env:         func(n string) (string, bool) { v, ok := env[n]; return v, ok },
		EnvKeys:     func() []string { return []string{"SECRET", "HOME", "1X"} },
		EnvDefaults: map[string]string{"PORT": "8080", "HOME": "/default"},
	}
}

const envKeysSrc = `process.env.set("MINE", "m")
process.env.delete("SECRET")
console.log(process.env.keys())
console.log(process.env.toObject().get("HOME"), process.env.toObject().size)
console.log(process.env)
console.log(process.platform, [process.env])
class Env {}
console.log(new Env())
`

// keys, toObject and console.log(process.env) show the OS environment, the
// --env-file defaults and the program's own writes, minus its deletes; the OS
// wins over a default.
func TestEnvKeysListsTheVisibleEnvironment(t *testing.T) {
	got, err := runHost(t, envKeysSrc, envHost(vm.Permissions{Env: []string{""}}))
	want := "[ '1X', 'HOME', 'MINE', 'PORT' ]\n/h 4\n" +
		"Env { '1X': 'odd', HOME: '/h', MINE: 'm', PORT: '8080' }\n" +
		"linux [ Env { '1X': 'odd', HOME: '/h', MINE: 'm', PORT: '8080' } ]\nEnv {}\n"
	if err != nil || got != want {
		t.Errorf("err %v\n got %q\nwant %q", err, got, want)
	}
}

// A scoped grant lists only the granted names that exist, so a program learns
// nothing about the variables it cannot read.
func TestEnvKeysHonoursAScopedGrant(t *testing.T) {
	src := `console.log(process.env.keys(), process.env)
`
	got, err := runHost(t, src, envHost(vm.Permissions{Env: []string{"HOME", "NOPE"}}))
	if want := "[ 'HOME' ] Env { HOME: '/h' }\n"; err != nil || got != want {
		t.Errorf("err %v\n got %q\nwant %q", err, got, want)
	}
	got, err = runHost(t, src, envHost(vm.Permissions{}))
	if want := "[] Env {}\n"; err != nil || got != want {
		t.Errorf("no grant: err %v\n got %q\nwant %q", err, got, want)
	}
}

// Printing process itself expands its env field, as Node does.
func TestConsoleLogProcessShowsTheEnvironment(t *testing.T) {
	got, err := runHost(t, "console.log(process)\n", envHost(vm.Permissions{Env: []string{"HOME"}}))
	if want := "Env { HOME: '/h' }"; err != nil || !strings.Contains(got, "env: "+want) {
		t.Errorf("err %v\n got %q\nwant it to contain env: %s", err, got, want)
	}
}

// A Date prints as Node prints it: its ISO form, or Invalid Date.
func TestConsoleLogPrintsADateAsISO(t *testing.T) {
	got, err := runHost(t, `console.log(new Date(0), [new Date(86400000)], new Date("x"), { at: new Date(0) })
`, &vm.Host{})
	want := "1970-01-01T00:00:00.000Z [ 1970-01-02T00:00:00.000Z ] Invalid Date { at: 1970-01-01T00:00:00.000Z }\n"
	if err != nil || got != want {
		t.Errorf("err %v\n got %q\nwant %q", err, got, want)
	}
}
