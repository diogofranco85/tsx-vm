package compiler

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Publishing metadata of tsv.package.json (name, version, author, repository,
// main). Syntax of author, repository and main is checked whenever the
// manifest loads; name and version are strict only for `tsv publish`.

var (
	pubNameRe  = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*/[a-z0-9][a-z0-9._-]*$`)
	plainVerRe = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$`)
	emailRe    = regexp.MustCompile(`^[^@\s<>]+@[^@\s<>]+\.[^@\s<>]+$`)
	ociSegRe   = regexp.MustCompile(`^[a-z0-9]+([._-][a-z0-9]+)*$`)
	hostRe     = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]*[a-z0-9])?(:[0-9]{1,5})?$`)
	authorStrR = regexp.MustCompile(`^([^<(]*?)\s*(?:<([^>]*)>)?\s*(?:\(([^)]*)\))?$`)
)

// Author is the parsed "author" key.
type Author struct {
	Name  string `json:"name"`
	Email string `json:"email,omitempty"`
	URL   string `json:"url,omitempty"`
}

// ParseAuthor reads the object form or npm's string form "Name <email> (url)".
func ParseAuthor(raw json.RawMessage) (Author, error) {
	var a Author
	var s string
	if json.Unmarshal(raw, &s) == nil {
		m := authorStrR.FindStringSubmatch(strings.TrimSpace(s))
		if m == nil {
			return a, errorf("author %q is not \"Name <email> (url)\"", s)
		}
		a = Author{Name: m[1], Email: m[2], URL: m[3]}
	} else if err := json.Unmarshal(raw, &a); err != nil {
		return a, errorf("author must be a string or an object {name, email, url}")
	}
	if a.Name == "" {
		return a, errorf("author has no name")
	}
	if a.Email != "" && !emailRe.MatchString(a.Email) {
		return a, errorf("author email %q is not an email address", a.Email)
	}
	return a, nil
}

// splitRepository splits "host/path"; the error says what is wrong.
func splitRepository(repo string) (host, path string, err error) {
	host, path, ok := strings.Cut(repo, "/")
	if !ok || strings.Contains(repo, "://") || !hostRe.MatchString(host) ||
		!(strings.Contains(host, ".") || strings.HasPrefix(host, "localhost")) {
		return "", "", errorf("repository %q must be <registry-host>/<path>, as in ghcr.io/owner/package", repo)
	}
	for _, s := range strings.Split(path, "/") {
		if !ociSegRe.MatchString(s) {
			return "", "", errorf("repository %q: %q is not a valid lowercase registry path segment", repo, s)
		}
	}
	return host, path, nil
}

func (m *Manifest) checkPublishKeys(file, src string) error {
	if len(m.Author) > 0 {
		if _, err := ParseAuthor(m.Author); err != nil {
			return keyErr(file, src, "author", "%v", err)
		}
	}
	if m.Repository != "" {
		if _, _, err := splitRepository(m.Repository); err != nil {
			return keyErr(file, src, "repository", "%v", err)
		}
	}
	if m.Main != "" {
		if filepath.IsAbs(m.Main) || filepath.VolumeName(m.Main) != "" || !strings.HasSuffix(m.Main, ".tsv") || !within(m.Dir, filepath.Join(m.Dir, filepath.FromSlash(m.Main))) {
			return keyErr(file, src, "main", "main %q must be a relative .tsv path inside the project", m.Main)
		}
	}
	return nil
}

// ValidateForPublish checks what `tsv publish` needs, positioned at the keys
// of the manifest file.
func (m *Manifest) ValidateForPublish() error {
	data, _ := os.ReadFile(filepath.Join(m.Dir, manifestFile))
	src := string(data)
	fail := func(key, format string, args ...any) error { return keyErr(m.File, src, key, format, args...) }
	if !pubNameRe.MatchString(m.Name) {
		return fail("name", "name %q must be \"<owner>/<package>\" in lowercase ([a-z0-9._-]) to be published", m.Name)
	}
	if !plainVerRe.MatchString(m.Version) {
		return fail("version", "version %q must be semver without a leading v (0.1.0)", m.Version)
	}
	if m.Repository == "" {
		return fail("name", "no \"repository\" in %s: set it to where tsv publish pushes, e.g. \"ghcr.io/%s\"", m.File, m.Name)
	}
	host, path, err := splitRepository(m.Repository)
	if err != nil { // load already checked it; kept for a manifest built in memory
		return fail("repository", "%v", err)
	}
	if host == "ghcr.io" && path != m.Name {
		return fail("repository", "repository %q must be ghcr.io/%s (the package name, in lowercase)", m.Repository, m.Name)
	}
	return nil
}
