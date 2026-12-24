package compiler

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// PublishOptions are the flags of `tsv publish`.
type PublishOptions struct {
	SignKey  string // key file for the signature (stage 39c); empty = unsigned
	DryRun   bool
	Tags     []string // extra, non-version tags (latest)
	TokenEnv string   // name of the environment variable holding the token
	Build    BuildOptions
}

// PublishResult is what was (or, with DryRun, would be) pushed.
type PublishResult struct {
	Ref      string // host/path:version
	Manifest []byte
	Digest   string // of the manifest
	Layers   []ociDesc
	KeyID    string
}

// Publish builds the library of the project governing dir and pushes it.
func Publish(dir string, o PublishOptions) (*PublishResult, error) {
	p, err := FindProject(dir)
	if err != nil {
		return nil, err
	}
	m := p.Manifest
	if m == nil {
		return nil, errorf("no tsv.package.json found in %s or above", dir)
	}
	if err := m.RequireLibrary("tsv publish"); err != nil {
		return nil, err
	}
	if err := m.ValidateForPublish(); err != nil {
		return nil, err
	}
	for _, t := range o.Tags {
		if !ociSegRe.MatchString(t) || plainVerRe.MatchString(t) {
			return nil, errorf("--tag %q must be a name like latest, not a version: versions come from tsv.package.json", t)
		}
	}
	host, path, _ := splitRepository(m.Repository)
	entry := filepath.Join(m.Dir, "index.tsv")
	if m.Main != "" {
		entry = filepath.Join(m.Dir, filepath.FromSlash(m.Main))
	}
	if _, err := os.Stat(entry); err != nil {
		return nil, errorf("the entry file %s does not exist; create index.tsv or set \"main\" in %s", entry, m.File)
	}
	tmp, err := os.MkdirTemp("", "tsv-publish-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	r, err := BuildLibrary(entry, o.Build)
	if err != nil {
		return nil, err
	}
	tsvl, dtsv, err := WriteLibrary(r, filepath.Join(tmp, "index"+LibSuffix))
	if err != nil {
		return nil, err
	}
	if err := CheckLibrary(tsvl); err != nil {
		return nil, errorf("the library does not link against its own declarations: %v", err)
	}
	res := &PublishResult{Ref: host + "/" + path + ":" + m.Version}
	if o.SignKey != "" {
		if res.KeyID, err = SignLibrary(tsvl, o.SignKey); err != nil {
			return nil, err
		}
	}
	libData, err := os.ReadFile(tsvl)
	if err != nil {
		return nil, err
	}
	declData, err := os.ReadFile(dtsv)
	if err != nil {
		return nil, err
	}
	cfg := ociConfig{Name: m.Name, Version: m.Version, Description: m.Description,
		Dependencies: m.TSV.Dependencies, PeerDependencies: m.TSV.PeerDependencies, PeerDependenciesMeta: m.TSV.PeerDependenciesMeta}
	ann := map[string]string{
		annTitle:                               m.Name,
		"org.opencontainers.image.version":     m.Version,
		"org.opencontainers.image.created":     time.Now().UTC().Format(time.RFC3339),
		"org.opencontainers.image.source":      sourceURL(m),
		"org.opencontainers.image.authors":     "",
		"org.opencontainers.image.description": m.Description,
	}
	if len(m.Author) > 0 {
		a, _ := ParseAuthor(m.Author)
		cfg.Author = &a
		ann["org.opencontainers.image.authors"] = strings.TrimSpace(a.Name + " <" + a.Email + ">")
		if a.Email == "" {
			ann["org.opencontainers.image.authors"] = a.Name
		}
	}
	for k, v := range ann {
		if v == "" {
			delete(ann, k)
		}
	}
	cfgData, err := json.Marshal(cfg)
	if err != nil {
		return nil, err
	}
	man := ociManifest{SchemaVersion: 2, MediaType: ociManifestType, ArtifactType: ociArtifactType,
		Config:      desc(ociConfigType, cfgData, ""),
		Layers:      []ociDesc{desc(ociLibType, libData, "index.tsvl"), desc(ociDeclType, declData, "index.d.tsv")},
		Annotations: ann}
	if res.Manifest, err = json.MarshalIndent(man, "", "  "); err != nil {
		return nil, err
	}
	res.Digest, res.Layers = digestOf(res.Manifest), append([]ociDesc{man.Config}, man.Layers...)
	if o.DryRun {
		return res, nil
	}
	token := registryToken(o.TokenEnv)
	if token == "" {
		return nil, errorf("no registry token: set GITHUB_TOKEN (a token with write:packages) or TSV_REGISTRY_TOKEN, or name the variable with --registry-token-env")
	}
	c, err := newOCIClient(host, path, strings.SplitN(path, "/", 2)[0], token, true)
	if err != nil {
		return nil, err
	}
	if ok, err := c.exists("/manifests/" + m.Version); err != nil {
		return nil, err
	} else if ok {
		return nil, errorf("%s is already published: a version is immutable; bump \"version\" in %s", res.Ref, m.File)
	}
	for _, b := range [][]byte{cfgData, libData, declData} {
		if err := c.putBlob(b); err != nil {
			return nil, err
		}
	}
	for _, tag := range append([]string{m.Version}, o.Tags...) {
		if err := c.putManifest(tag, res.Manifest); err != nil {
			return nil, err
		}
	}
	return res, nil
}

// sourceURL links the package to its repository on GitHub (ghcr.io reads the
// org.opencontainers.image.source annotation for that): "homepage", else the
// git remote "origin" when it is there.
func sourceURL(m *Manifest) string {
	if m.Homepage != "" {
		return m.Homepage
	}
	cmd := exec.Command("git", "-C", m.Dir, "remote", "get-url", "origin")
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	u := strings.TrimSpace(string(out))
	u = strings.TrimSuffix(strings.Replace(u, "git@github.com:", "https://github.com/", 1), ".git")
	if !strings.HasPrefix(u, "https://") || strings.Contains(u, "@") { // never leak credentials embedded in a remote
		return ""
	}
	return u
}
