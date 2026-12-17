package compiler

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/diogofranco85/tsx-vm/vm"
)

const signedMain = "import { add } from \"./lib.tsvl\"\nconsole.log(add(1, 2))\n"

// signedLib builds the fixture library and signs it with a new key; it
// returns the project dir and the public key text.
func signedLib(t *testing.T, manifest func(pub string) string) (string, string) {
	t.Helper()
	dir := writeFiles(t, map[string]string{"lib.tsv": libFixture, "helper.tsv": libHelper})
	buildLib(t, dir, "lib.tsv")
	key := filepath.Join(t.TempDir(), "k.key")
	pub, err := GenerateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := SignLibrary(filepath.Join(dir, "lib.tsvl"), key); err != nil {
		t.Fatal(err)
	}
	ps := KeyString(pub)
	if manifest != nil {
		os.WriteFile(filepath.Join(dir, "tsv.package.json"), []byte(manifest(ps)), 0o644)
	}
	os.WriteFile(filepath.Join(dir, "main.tsv"), []byte(signedMain), 0o644)
	return dir, ps
}

func buildMain(dir string) error {
	_, err := BuildFile(filepath.Join(dir, "main.tsv"))
	return err
}

func trusting(keys string, require bool) func(string) string {
	return func(pub string) string {
		if keys == "" {
			keys = `"` + pub + `"`
		}
		r := ""
		if require {
			r = `, "requireSigned": true`
		}
		return `{"tsv": {"trustedKeys": [` + keys + `]` + r + `}}`
	}
}

func wantErr(t *testing.T, err error, sub string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), sub) {
		t.Fatalf("error = %v, want it to contain %q", err, sub)
	}
}

func TestSignedLibraryRoundTrip(t *testing.T) {
	dir, _ := signedLib(t, trusting("", true))
	if err := buildMain(dir); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "lib.tsvl"))
	lib, err := vm.UnmarshalLibrary(data)
	if err != nil || lib.KeyID == "" || !strings.Contains(lib.Disassemble(), "signed by key "+lib.KeyID) {
		t.Fatalf("signer not recorded: %v", err)
	}
}

func TestTamperedSignedLibraryIsRefused(t *testing.T) {
	dir, _ := signedLib(t, trusting("", false))
	path := filepath.Join(dir, "lib.tsvl")
	data, _ := os.ReadFile(path)
	lib, _ := vm.UnmarshalLibrary(data)
	lib.Decl += "\n// edited\n" // content changes, key id and signature stay
	data, _ = lib.Marshal()
	os.WriteFile(path, data, 0o644)
	wantErr(t, buildMain(dir), "main.tsv:1:21: the signature of the library lib by key "+lib.KeyID+" is not valid")

	// A .d.tsv next to a signed library that is not the signed text.
	dir, _ = signedLib(t, trusting("", false))
	os.WriteFile(filepath.Join(dir, "lib.d.tsv"), []byte("export declare function add(a: number, b: number): string;\n"), 0o644)
	wantErr(t, buildMain(dir), "lib.d.tsv differs from the declarations signed")
}

func TestUnknownKeyAndRequireSigned(t *testing.T) {
	other := "ed25519:" + strings.Repeat("ab", 32)
	dir, _ := signedLib(t, trusting(`"`+other+`"`, false))
	wantErr(t, buildMain(dir), "is signed by key")
	wantErr(t, buildMain(dir), "not in tsv.trustedKeys")
	// No manifest at all: a signed library from an unknown key is refused too.
	os.Remove(filepath.Join(dir, "tsv.package.json"))
	wantErr(t, buildMain(dir), "not in tsv.trustedKeys")

	// Unsigned loads by default, and is refused by requireSigned.
	dir = writeFiles(t, map[string]string{"lib.tsv": libFixture, "helper.tsv": libHelper, "main.tsv": signedMain})
	buildLib(t, dir, "lib.tsv")
	if err := buildMain(dir); err != nil {
		t.Fatalf("unsigned: %v", err)
	}
	os.WriteFile(filepath.Join(dir, "tsv.package.json"), []byte(`{"tsv": {"requireSigned": true}}`), 0o644)
	wantErr(t, buildMain(dir), "main.tsv:1:21: the library lib is not signed")
}

func TestManifestRejectsABadTrustedKey(t *testing.T) {
	dir := writeFiles(t, map[string]string{"tsv.package.json": `{"tsv": {"trustedKeys": ["nope"]}}`, "m.tsv": "console.log(1)\n"})
	_, err := BuildFile(filepath.Join(dir, "m.tsv"))
	wantErr(t, err, "is not a public key")
}

func TestKeygenFileMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.key")
	if _, err := GenerateKey(path); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", st.Mode().Perm())
	}
	if _, err := GenerateKey(path); err == nil {
		t.Error("overwrote a key")
	}
	os.Chmod(path, 0o644)
	_, err := SignLibrary("unused.tsvl", path)
	wantErr(t, err, "readable by other users")
}

func TestRemotePackageShippingALibrary(t *testing.T) {
	hub := remoteEnv(t)
	src := writeFiles(t, map[string]string{"lib.tsv": libFixture, "helper.tsv": libHelper})
	buildLib(t, src, "lib.tsv")
	key := filepath.Join(t.TempDir(), "k.key")
	pub, _ := GenerateKey(key)
	if _, err := SignLibrary(filepath.Join(src, "lib.tsvl"), key); err != nil {
		t.Fatal(err)
	}
	tsvl, _ := os.ReadFile(filepath.Join(src, "lib.tsvl"))
	dtsv, _ := os.ReadFile(filepath.Join(src, "lib.d.tsv"))
	publish(t, hub, "u/geo", "v1.0.0", map[string]string{"index.tsvl": string(tsvl), "index.d.tsv": string(dtsv)})

	dir := t.TempDir()
	writeTree(t, dir, map[string]string{
		"tsv.package.json": `{"name":"app","tsv":{"dependencies":{},"trustedKeys":["` + KeyString(pub) + `"],"requireSigned":true}}`,
		"main.tsv":         "import { add } from \"github.com/u/geo\"\nconsole.log(add(1, 2))\n"})
	if _, err := Add(dir, "github.com/u/geo", "v1.0.0"); err != nil {
		t.Fatal(err)
	}
	if err := buildMain(dir); err != nil {
		t.Fatalf("build: %v", err)
	}
	if sum, _ := os.ReadFile(filepath.Join(dir, "tsv.sum")); !strings.Contains(string(sum), "github.com/u/geo v1.0.0 h1:") || !strings.HasSuffix(string(sum), " signer:"+vm.KeyID(pub)+"\n") {
		t.Fatalf("tsv.sum: %q", sum)
	}
	// get kept the manifest's own keys.
	if man, _ := os.ReadFile(filepath.Join(dir, "tsv.package.json")); !strings.Contains(string(man), "trustedKeys") || !strings.Contains(string(man), "requireSigned") {
		t.Fatalf("manifest lost its keys: %s", man)
	}
	if _, err := Vendor(dir, false); err != nil {
		t.Fatal(err)
	}
	vend := filepath.Join(dir, "vendor", "github.com", "u", "geo@v1.0.0")
	if _, err := os.Stat(filepath.Join(vend, "index.tsvl")); err != nil {
		t.Fatalf("vendor lacks the library: %v", err)
	}
	setGitRewrite(t, "github.com/=/nonexistent/")
	t.Setenv("TSV_CACHE", t.TempDir())
	if err := buildMain(dir); err != nil {
		t.Fatalf("build from vendor: %v", err)
	}
	// A modified library in vendor/ fails tsv.sum before anything reads it.
	data, _ := os.ReadFile(filepath.Join(vend, "index.tsvl"))
	data[len(data)/2] ^= 1
	os.WriteFile(filepath.Join(vend, "index.tsvl"), data, 0o644)
	wantErr(t, buildMain(dir), "checksum mismatch for github.com/u/geo@v1.0.0")
}
