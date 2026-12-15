package compiler

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func manifestIn(t *testing.T, body string) (*Manifest, error) {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, "tsv.package.json")
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return loadManifest(p, "tsv.package.json")
}

func TestManifestPermissionsAndProfiles(t *testing.T) {
	m, err := manifestIn(t, `{"tsv":{"permissions":{
  "read": ["./data"], "env": true, "net": ["api.example.com:443"],
  "profiles": {"dev": {"write": ["./out"], "read": ["/etc"]}, "prod": {"all": true}}}}}`)
	if err != nil {
		t.Fatal(err)
	}
	base, _ := m.Effective("")
	if got := base.Read.Scopes[0]; got != filepath.Join(m.Dir, "data") {
		t.Errorf("read resolves against the manifest dir, got %s", got)
	}
	if !base.Env.Whole || base.Write.Set {
		t.Errorf("env true / write absent: %+v", base)
	}
	dev, err := m.Effective("dev")
	if err != nil || len(dev.Read.Scopes) != 2 || len(dev.Write.Scopes) != 1 {
		t.Errorf("a profile adds to the base: %+v %v", dev, err)
	}
	if p, _ := m.Effective("prod"); !p.VM().All {
		t.Error("profile all")
	}
	if _, err := m.Effective("nope"); err == nil || !strings.Contains(err.Error(), `unknown permission profile "nope"`) || !strings.Contains(err.Error(), "dev, prod") {
		t.Errorf("unknown profile: %v", err)
	}
	if got := strings.Join(m.ProfileNames(), ","); got != "dev,prod" {
		t.Error(got)
	}
}

func TestManifestPermissionErrors(t *testing.T) {
	cases := []struct{ body, want string }{
		{"{\"tsv\":{\"permissions\":{\n  \"raed\": true}}}", `tsv.package.json:2:3: unknown "permissions" key "raed"; did you mean "read"?`},
		{"{\"tsv\":{\"permissions\":{\n  \"read\": 5}}}", `tsv.package.json:2:3: "read" must be true, false or a list of strings`},
		{"{\"tsv\":{\"permissions\":{\n  \"net\": [\"h:99999\"]}}}", `tsv.package.json:2:3: "h:99999" has an invalid port`},
		{"{\"tsv\":{\"permissions\":{\n  \"profiles\": {\"dev\": {\n \"x\": 1}}}}}", `tsv.package.json:3:2: unknown profile "dev" key "x"`},
		{"{\"tsv\":{\"permissions\":{\n  \"profiles\": 3}}}", `tsv.package.json:2:3: "profiles" must be an object`},
		{"{\"tsv\":{\"permissions\":[]}}", `"permissions" must be an object`},
	}
	for _, c := range cases {
		_, err := manifestIn(t, c.body)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s\n got: %v\nwant: %s", c.body, err, c.want)
		}
	}
}

func TestImportPolicy(t *testing.T) {
	if !(ImportPolicy{}).Allows("github.com/a/b") {
		t.Error("no import key restricts nothing")
	}
	p := ImportPolicy{Restrict: true, Hosts: []string{"github.com", "gitlab.com/x"}}
	for mod, want := range map[string]bool{"github.com/a/b": true, "gitlab.com/x/y": true, "gitlab.com/z/y": false, "github.community/a/b": false} {
		if p.Allows(mod) != want {
			t.Errorf("%s: want %v", mod, want)
		}
	}
	if (ImportPolicy{Restrict: true}).Allows("github.com/a/b") {
		t.Error("an empty list denies")
	}
}

func TestManifestPermissionKeyPositions(t *testing.T) {
	cases := []struct{ body, want string }{
		// a base key after a profile spelling the same key
		{"{\"tsv\":{\"permissions\":{\n \"profiles\": {\"a\": {\"net\": true}},\n \"net\": 5}}}", "tsv.package.json:3:2: \"net\" must be"},
		// a profile named like a kind
		{"{\"tsv\":{\"permissions\":{\n \"profiles\": {\"read\": {\n  \"read\": 5}}}}}", "tsv.package.json:3:3: \"read\" must be"},
		{"{\"tsv\":{\"permissions\":{\n \"read\": null}}}", "tsv.package.json:2:2: \"read\" must be true, false or a list"},
		{"{\"tsv\":{\"permissions\":{\n \"import\": null}}}", "tsv.package.json:2:2: \"import\" must be true, false or a list"},
	}
	for _, c := range cases {
		_, err := manifestIn(t, c.body)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s\n got: %v\nwant: %s", c.body, err, c.want)
		}
	}
}

func TestDependencyPermissionsAreNotValidated(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "tsv.package.json")
	os.WriteFile(p, []byte(`{"tsv":{"permissions":{"read":5}}}`), 0o644)
	if _, err := loadManifestWith(p, "dep/tsv.package.json", false); err != nil {
		t.Fatal(err)
	}
}
