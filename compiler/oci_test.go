package compiler

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/diogofranco85/tsx-vm/vm"
)

// fakeReg is an in-process OCI registry for the repository o/p, with the
// bearer-token flow of ghcr.io.
type fakeReg struct {
	mu                  sync.Mutex
	srv                 *httptest.Server
	blobs               map[string][]byte
	tags                map[string][]byte
	private             bool // the token endpoint wants the password `secret`
	secret              string
	pageSize            int
	corrupt, oversize   bool
	uploads, tokenCalls int
	basicSeen           bool
}

func newFakeReg(t *testing.T) *fakeReg {
	t.Helper()
	r := &fakeReg{blobs: map[string][]byte{}, tags: map[string][]byte{}, private: true, secret: "s3cret-token"}
	r.srv = httptest.NewServer(http.HandlerFunc(r.serve))
	t.Cleanup(r.srv.Close)
	old := ociRewrite
	ociRewrite = "ghcr.io=" + r.srv.URL
	t.Cleanup(func() { ociRewrite = old })
	cache := filepath.Join(t.TempDir(), "cache")
	t.Setenv("TSV_CACHE", cache)
	t.Cleanup(func() { removeTree(cache) }) // the cache is read-only by design
	t.Setenv("GITHUB_TOKEN", r.secret)
	t.Setenv("TSV_REGISTRY_TOKEN", "")
	return r
}

func (r *fakeReg) serve(w http.ResponseWriter, q *http.Request) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if q.URL.Path == "/token" {
		r.tokenCalls++
		_, pw, ok := q.BasicAuth()
		r.basicSeen = r.basicSeen || ok
		if r.private && pw != r.secret {
			http.Error(w, "denied", 403)
			return
		}
		io.WriteString(w, `{"token":"good"}`)
		return
	}
	if q.Header.Get("Authorization") != "Bearer good" {
		w.Header().Set("WWW-Authenticate", `Bearer realm="`+r.srv.URL+`/token",service="fake",scope="repository:o/p:pull"`)
		w.WriteHeader(401)
		return
	}
	p, ok := strings.CutPrefix(q.URL.Path, "/v2/o/p/")
	if !ok {
		http.NotFound(w, q)
		return
	}
	switch {
	case p == "blobs/uploads/" && q.Method == "POST":
		w.Header().Set("Location", "/v2/o/p/blobs/uploads/u1")
		w.WriteHeader(202)
	case strings.HasPrefix(p, "blobs/uploads/") && q.Method == "PUT":
		data, _ := io.ReadAll(q.Body)
		d := q.URL.Query().Get("digest")
		if digestOf(data) != d {
			http.Error(w, "digest invalid", 400)
			return
		}
		r.uploads++
		r.blobs[d] = data
		w.WriteHeader(201)
	case strings.HasPrefix(p, "blobs/"):
		data, ok := r.blobs[strings.TrimPrefix(p, "blobs/")]
		switch {
		case !ok:
			w.WriteHeader(404)
		case q.Method == "HEAD":
			w.WriteHeader(200)
		default:
			if r.corrupt {
				data = append([]byte("X"), data[1:]...)
			}
			if r.oversize {
				data = append(append([]byte{}, data...), make([]byte, 100)...)
			}
			w.Write(data)
		}
	case strings.HasPrefix(p, "manifests/"):
		tag := strings.TrimPrefix(p, "manifests/")
		if q.Method == "PUT" {
			r.tags[tag], _ = io.ReadAll(q.Body)
			w.WriteHeader(201)
			return
		}
		data, ok := r.tags[tag]
		switch {
		case !ok:
			w.WriteHeader(404)
		case q.Method == "HEAD":
			w.WriteHeader(200)
		default:
			w.Write(data)
		}
	case p == "tags/list":
		var all []string
		for t := range r.tags {
			all = append(all, t)
		}
		sortStrings(all)
		start := 0
		if s := q.URL.Query().Get("last"); s != "" {
			start, _ = strconv.Atoi(s)
		}
		end := len(all)
		if r.pageSize > 0 && start+r.pageSize < end {
			end = start + r.pageSize
			w.Header().Set("Link", `</v2/o/p/tags/list?n=1&last=`+strconv.Itoa(end)+`>; rel="next"`)
		}
		json.NewEncoder(w).Encode(map[string]any{"name": "o/p", "tags": all[start:end]})
	default:
		http.NotFound(w, q)
	}
}

func sortStrings(s []string) {
	for i := range s {
		for j := i + 1; j < len(s); j++ {
			if s[j] < s[i] {
				s[i], s[j] = s[j], s[i]
			}
		}
	}
}

func pkgProject(t *testing.T, version string, extra string) string {
	t.Helper()
	return writeFiles(t, map[string]string{
		"tsv.package.json": `{
  "name": "o/p",
  "type": "library",
  "version": "` + version + `",
  "author": "Ann <ann@example.com>",
  "repository": "ghcr.io/o/p"` + extra + `
}`,
		"index.tsv": "export function add(a: number, b: number): number { return a + b }\n",
	})
}

func consumer(t *testing.T, manifest string) string {
	t.Helper()
	return writeFiles(t, map[string]string{
		"tsv.package.json": manifest,
		"main.tsv":         "import { add } from \"ghcr.io/o/p\"\nconsole.log(add(1, 2))\n",
	})
}

func TestPublishAndConsume(t *testing.T) {
	reg := newFakeReg(t)
	pub := pkgProject(t, "0.1.0", "")
	res, err := Publish(pub, PublishOptions{Tags: []string{"latest"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(reg.blobs) != 3 || reg.tags["0.1.0"] == nil || reg.tags["latest"] == nil || digestOf(reg.tags["0.1.0"]) != res.Digest {
		t.Fatalf("registry state: %d blobs, tags %v", len(reg.blobs), len(reg.tags))
	}
	var m ociManifest
	json.Unmarshal(reg.tags["0.1.0"], &m)
	if m.ArtifactType != ociArtifactType || m.Config.MediaType != ociConfigType || m.Layers[0].MediaType != ociLibType || m.Layers[1].MediaType != ociDeclType ||
		m.Annotations["org.opencontainers.image.version"] != "0.1.0" || m.Annotations["org.opencontainers.image.authors"] != "Ann <ann@example.com>" {
		t.Errorf("manifest: %s", reg.tags["0.1.0"])
	}
	// A version is immutable.
	if _, err := Publish(pub, PublishOptions{}); err == nil || !strings.Contains(err.Error(), "already published") {
		t.Errorf("republish: %v", err)
	}
	// A new version skips the blobs the registry has (library and declarations).
	reg.uploads = 0
	if _, err := Publish(pkgProjectAt(t, pub, "0.1.1"), PublishOptions{}); err != nil {
		t.Fatal(err)
	}
	if reg.uploads != 1 {
		t.Errorf("uploads = %d, want only the new config", reg.uploads)
	}
	// Consume: no version = the highest tag; the manifest stores vX.Y.Z.
	app := consumer(t, `{"name":"app"}`)
	got, err := Add(app, "ghcr.io/o/p", "")
	if err != nil || got != "ghcr.io/o/p@v0.1.1" {
		t.Fatalf("Add = %q, %v", got, err)
	}
	if got, err = Add(app, "ghcr.io/o/p", "0.1.0"); err != nil || got != "ghcr.io/o/p@v0.1.0" {
		t.Fatalf("Add 0.1.0 = %q, %v", got, err)
	}
	sum, _ := os.ReadFile(filepath.Join(app, "tsv.sum"))
	if !strings.HasPrefix(string(sum), "ghcr.io/o/p v0.1.0 h1:") {
		t.Errorf("tsv.sum = %q", sum)
	}
	prog, err := BuildFile(filepath.Join(app, "main.tsv"))
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if err := vm.Run(prog, &out, io.Discard); err != nil || out.String() != "3\n" {
		t.Fatalf("run: %q %v", out.String(), err)
	}
	// The tree pins the manifest digest: the registry moving the tag is caught.
	if _, err := Install(app, true, false); err != nil {
		t.Fatal(err)
	}
	if _, err := Vendor(app, false); err != nil {
		t.Fatal(err)
	}
	if _, err := Install(app, true, false); err != nil { // now read from vendor/
		t.Fatal(err)
	}
	// The registry moves the tag to another manifest: a fresh cache is refused.
	os.RemoveAll(filepath.Join(app, "vendor"))
	cache, _ := cacheRoot()
	removeTree(cache)
	reg.tags["0.1.0"] = []byte(strings.Replace(string(reg.tags["0.1.0"]), "0.1.0", "0.1.0 ", 1))
	_, err = Install(app, true, false)
	wantErr(t, err, "checksum mismatch")
}

// pkgProjectAt rewrites the version of an existing publishable project.
func pkgProjectAt(t *testing.T, dir, version string) string {
	t.Helper()
	p := filepath.Join(dir, "tsv.package.json")
	data, _ := os.ReadFile(p)
	s := strings.Replace(string(data), `"version": "0.1.0"`, `"version": "`+version+`"`, 1)
	os.WriteFile(p, []byte(s), 0o644)
	return dir
}

func TestAnonymousPullAndTokenNeverPrinted(t *testing.T) {
	reg := newFakeReg(t)
	if _, err := Publish(pkgProject(t, "0.1.0", ""), PublishOptions{}); err != nil {
		t.Fatal(err)
	}
	reg.private, reg.basicSeen = false, false
	t.Setenv("GITHUB_TOKEN", "")
	if _, err := Add(consumer(t, `{"name":"app"}`), "ghcr.io/o/p", ""); err != nil {
		t.Fatal(err)
	}
	if reg.basicSeen {
		t.Error("an anonymous pull sent credentials")
	}
	// A wrong token on a private registry: refused, and the text has no token.
	reg.private = true
	t.Setenv("TSV_BAD", "wrong-token-value")
	_, err := Publish(pkgProjectAt(t, pkgProject(t, "0.1.0", ""), "0.2.0"), PublishOptions{TokenEnv: "TSV_BAD"})
	if err == nil || !strings.Contains(err.Error(), "refused") || strings.Contains(err.Error(), "wrong-token-value") {
		t.Errorf("bad token: %v", err)
	}
	// No token at all.
	if _, err := Publish(pkgProject(t, "0.3.0", ""), PublishOptions{}); err == nil || !strings.Contains(err.Error(), "no registry token") {
		t.Errorf("no token: %v", err)
	}
}

func TestDryRunTouchesNoNetwork(t *testing.T) {
	reg := newFakeReg(t)
	res, err := Publish(pkgProject(t, "0.1.0", ""), PublishOptions{DryRun: true})
	if err != nil || len(res.Layers) != 3 || !strings.Contains(string(res.Manifest), "application/vnd.tsv.package.v1") {
		t.Fatalf("%v %v", res, err)
	}
	if reg.tokenCalls != 0 || len(reg.blobs) != 0 {
		t.Error("dry run used the network")
	}
}

func TestRegistryRejectsBadContent(t *testing.T) {
	reg := newFakeReg(t)
	if _, err := Publish(pkgProject(t, "0.1.0", ""), PublishOptions{}); err != nil {
		t.Fatal(err)
	}
	for name, set := range map[string]func(){
		"digest mismatch":      func() { reg.corrupt = true },
		"larger than declared": func() { reg.oversize = true },
	} {
		reg.corrupt, reg.oversize = false, false
		set()
		_, err := Add(consumer(t, `{"name":"app"}`), "ghcr.io/o/p", "0.1.0")
		if err == nil || !strings.Contains(err.Error(), "digest or size") && !strings.Contains(err.Error(), "larger than") {
			t.Errorf("%s: %v", name, err)
		}
	}
	// A declared size over the limit is refused before downloading.
	c, _ := newOCIClient("ghcr.io", "o/p", "o", "", false)
	if _, err := c.getBlob(digestOf(nil), ociMaxBlob+1); err == nil || !strings.Contains(err.Error(), "limit") {
		t.Errorf("limit: %v", err)
	}
}

func TestLatestFollowsPaginationAndSemver(t *testing.T) {
	reg := newFakeReg(t)
	reg.pageSize = 1
	for _, v := range []string{"0.9.0", "0.10.0", "0.2.0", "latest", "1.0.0-rc.1"} {
		reg.tags[v] = []byte("{}")
	}
	if got, err := ociLatest("ghcr.io/o/p"); err != nil || got != "v1.0.0-rc.1" {
		t.Errorf("latest = %q, %v", got, err)
	}
	delete(reg.tags, "1.0.0-rc.1")
	if got, _ := ociLatest("ghcr.io/o/p"); got != "v0.10.0" {
		t.Errorf("latest = %q", got)
	}
}

func TestSignedPackageFromRegistry(t *testing.T) {
	newFakeReg(t)
	key := filepath.Join(t.TempDir(), "k.key")
	pk, err := GenerateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Publish(pkgProject(t, "0.1.0", ""), PublishOptions{SignKey: key}); err != nil {
		t.Fatal(err)
	}
	ok := consumer(t, `{"name":"app","tsv":{"trustedKeys":["`+KeyString(pk)+`"],"requireSigned":true}}`)
	if _, err := Add(ok, "ghcr.io/o/p", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := BuildFile(filepath.Join(ok, "main.tsv")); err != nil {
		t.Fatal(err)
	}
	other := consumer(t, `{"name":"app","tsv":{"trustedKeys":[]}}`)
	if _, err := Add(other, "ghcr.io/o/p", ""); err != nil {
		t.Fatal(err)
	}
	_, err = BuildFile(filepath.Join(other, "main.tsv"))
	wantErr(t, err, "not in tsv.trustedKeys")
}

func TestPackageManifestValidation(t *testing.T) {
	cases := []struct{ name, manifest, want string }{
		{"author", `{"author": "<x>"}`, "tsv.package.json:1:2: author"},
		{"email", "{\n  \"author\": {\"name\": \"A\", \"email\": \"nope\"}\n}", "tsv.package.json:2:3: author email"},
		{"repo scheme", "{\n  \"repository\": \"https://ghcr.io/o/p\"\n}", "tsv.package.json:2:3: repository"},
		{"repo upper", "{\n  \"repository\": \"ghcr.io/O/p\"\n}", "valid lowercase"},
		{"main", "{\n  \"main\": \"../x.tsv\"\n}", "tsv.package.json:2:3: main"},
	}
	for _, c := range cases {
		dir := writeFiles(t, map[string]string{"tsv.package.json": c.manifest})
		_, err := loadManifest(filepath.Join(dir, "tsv.package.json"), "tsv.package.json")
		wantErr(t, err, c.want)
	}
	pub := []struct{ name, edit, want string }{
		{"plain name", `"name": "o/p"`, `"name": "plain"`},
		{"v prefix", `"version": "0.1.0"`, `"version": "v0.1.0"`},
		{"repo mismatch", `"ghcr.io/o/p"`, `"ghcr.io/o/other"`},
	}
	for _, c := range pub {
		dir := pkgProject(t, "0.1.0", "")
		p := filepath.Join(dir, "tsv.package.json")
		data, _ := os.ReadFile(p)
		os.WriteFile(p, []byte(strings.Replace(string(data), c.edit, c.want, 1)), 0o644)
		_, err := Publish(dir, PublishOptions{DryRun: true})
		if err == nil || !strings.Contains(err.Error(), "tsv.package.json:") {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	// A plain name is fine while nothing is published; author accepts both forms.
	dir := writeFiles(t, map[string]string{"tsv.package.json": `{"name":"plain","author":{"name":"A"}}`})
	if _, err := loadManifest(filepath.Join(dir, "tsv.package.json"), "tsv.package.json"); err != nil {
		t.Error(err)
	}
}

func TestOCIClientRequiresHTTPS(t *testing.T) {
	old := ociRewrite
	defer func() { ociRewrite = old }()
	ociRewrite = "ghcr.io=http://example.com"
	if _, err := newOCIClient("ghcr.io", "o/p", "o", "", false); err == nil {
		t.Error("plain http to a remote host was accepted")
	}
	ociRewrite = "ghcr.io=http://127.0.0.1:5000"
	if _, err := newOCIClient("ghcr.io", "o/p", "o", "", false); err != nil {
		t.Error(err)
	}
}
