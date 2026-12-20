package compiler

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/diogofranco85/tsx-vm/vm"
)

// The tsv package format on an OCI registry (spec/decisions.md "tsv publish to
// OCI registries"): an image manifest with artifactType
// application/vnd.tsv.package.v1, a JSON config and two layers.

const (
	ociArtifactType = "application/vnd.tsv.package.v1"
	ociConfigType   = "application/vnd.tsv.config.v1+json"
	ociLibType      = "application/vnd.tsv.library.v1"
	ociDeclType     = "application/vnd.tsv.declarations.v1+text"
	annTitle        = "org.opencontainers.image.title"
)

type ociDesc struct {
	MediaType   string            `json:"mediaType"`
	Digest      string            `json:"digest"`
	Size        int64             `json:"size"`
	Annotations map[string]string `json:"annotations,omitempty"`
}

type ociManifest struct {
	SchemaVersion int               `json:"schemaVersion"`
	MediaType     string            `json:"mediaType"`
	ArtifactType  string            `json:"artifactType"`
	Config        ociDesc           `json:"config"`
	Layers        []ociDesc         `json:"layers"`
	Annotations   map[string]string `json:"annotations,omitempty"`
}

// ociConfig is the config blob: enough for a consumer to resolve the graph
// without fetching anything else.
type ociConfig struct {
	Name                 string              `json:"name"`
	Version              string              `json:"version"`
	Description          string              `json:"description,omitempty"`
	Author               *Author             `json:"author,omitempty"`
	Dependencies         map[string]string   `json:"dependencies,omitempty"`
	PeerDependencies     map[string]string   `json:"peerDependencies,omitempty"`
	PeerDependenciesMeta map[string]PeerMeta `json:"peerDependenciesMeta,omitempty"`
}

func desc(mt string, data []byte, title string) ociDesc {
	d := ociDesc{MediaType: mt, Digest: digestOf(data), Size: int64(len(data))}
	if title != "" {
		d.Annotations = map[string]string{annTitle: title}
	}
	return d
}

var blobDigestRe = regexpMust(`^sha256:[0-9a-f]{64}$`)

// ociDownload fetches mod@ver (ver is vX.Y.Z; the registry tag has no v) into
// dest as a tree: index.tsvl, index.d.tsv, a tsv.package.json made from the
// config blob and oci-manifest.json, the manifest as the registry sent it, so
// the tree's h1 hash pins the manifest digest too.
func ociDownload(mod, ver, dest string, onPct func(float64)) error {
	if !semverRe.MatchString(ver) {
		return errorf("cannot download %s@%s: a registry package needs a semver version (v1.2.3)", mod, ver)
	}
	files, err := ociFetch(mod, strings.TrimPrefix(ver, "v"), onPct)
	if err != nil {
		return errorf("cannot download %s@%s: %v", mod, ver, err)
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(filepath.Dir(dest), ".download-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(tmp, name), data, 0o444); err != nil {
			return err
		}
	}
	if err := os.Chmod(tmp, 0o555); err != nil {
		return err
	}
	if err := os.Rename(tmp, dest); err != nil {
		if _, serr := os.Stat(dest); serr == nil {
			return nil // another process finished the same download
		}
		return err
	}
	return nil
}

func ociPath(mod string) (host, repo string) {
	host, path, _ := strings.Cut(mod, "/")
	return host, strings.ToLower(path)
}

func ociFetch(mod, tag string, onPct func(float64)) (map[string][]byte, error) {
	host, repo := ociPath(mod)
	c, err := newOCIClient(host, repo, strings.SplitN(repo, "/", 2)[0], registryToken(""), false)
	if err != nil {
		return nil, err
	}
	raw, err := c.getManifest(tag)
	if err != nil {
		return nil, err
	}
	var m ociManifest
	if json.Unmarshal(raw, &m) != nil {
		return nil, errorf("the manifest is not valid JSON")
	}
	if m.ArtifactType != ociArtifactType || m.Config.MediaType != ociConfigType || len(m.Layers) != 2 ||
		m.Layers[0].MediaType != ociLibType || m.Layers[1].MediaType != ociDeclType {
		return nil, errorf("%s:%s is not a tsv package (artifactType %q)", repo, tag, m.ArtifactType)
	}
	blobs := make([][]byte, 3)
	var sum, read int64
	for _, d := range []ociDesc{m.Config, m.Layers[0], m.Layers[1]} {
		sum += d.Size
	}
	if onPct != nil && sum > 0 {
		c.onBytes = func(n int) { read += int64(n); onPct(float64(read) / float64(sum)) }
	}
	for i, d := range []ociDesc{m.Config, m.Layers[0], m.Layers[1]} {
		if !blobDigestRe.MatchString(d.Digest) {
			return nil, errorf("the manifest has a bad digest %q", d.Digest)
		}
		if blobs[i], err = c.getBlob(d.Digest, d.Size); err != nil {
			return nil, err
		}
	}
	var cfg ociConfig
	if json.Unmarshal(blobs[0], &cfg) != nil || cfg.Name != repo || cfg.Version != tag {
		return nil, errorf("the config of %s:%s names %q %q, not this package and version", repo, tag, cfg.Name, cfg.Version)
	}
	if _, err := vm.UnmarshalLibrary(blobs[1]); err != nil {
		return nil, errorf("the library is not a valid .tsvl: %v", err)
	}
	man := Manifest{Name: cfg.Name, Version: cfg.Version, Description: cfg.Description}
	if cfg.Author != nil {
		man.Author, _ = json.Marshal(cfg.Author)
	}
	man.TSV.Dependencies, man.TSV.PeerDependencies, man.TSV.PeerDependenciesMeta = cfg.Dependencies, cfg.PeerDependencies, cfg.PeerDependenciesMeta
	mj, err := json.MarshalIndent(&man, "", "  ")
	if err != nil {
		return nil, err
	}
	return map[string][]byte{"index.tsvl": blobs[1], "index.d.tsv": blobs[2], manifestFile: append(mj, '\n'), "oci-manifest.json": raw}, nil
}

// ociLatest is the highest semver tag of the package, as vX.Y.Z.
func ociLatest(mod string) (string, error) {
	host, repo := ociPath(mod)
	c, err := newOCIClient(host, repo, strings.SplitN(repo, "/", 2)[0], registryToken(""), false)
	if err != nil {
		return "", err
	}
	tags, err := c.tags()
	if err != nil {
		return "", errorf("cannot list the versions of %s: %v", mod, err)
	}
	best := ""
	for _, t := range tags {
		if v := "v" + t; plainVerRe.MatchString(t) && semverRe.MatchString(v) && (best == "" || cmpVersion(v, best) > 0) {
			best = v
		}
	}
	if best == "" {
		return "", errorf("%s has no semver tag; pin one explicitly with tsv add %s@<version>", mod, mod)
	}
	return best, nil
}

func regexpMust(s string) *regexp.Regexp { return regexp.MustCompile(s) }
