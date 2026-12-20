package compiler

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
)

// A minimal OCI Distribution (v1.1) client over net/http: what `tsv publish`
// and the download of registry packages need, nothing more.

const (
	ociMaxBlob     = 64 << 20 // per blob, both ways
	ociMaxManifest = 1 << 20
	ociMaxToken    = 1 << 20
)

// ociHosts are the registries a module path may name (host/owner/package).
var ociHosts = []string{"ghcr.io"}

// ociRewrite is "host=base URL": it points a registry host at another base
// (an httptest server). Only tests set it, never the environment.
var ociRewrite string

func ociHost(mod string) bool {
	host, _, _ := strings.Cut(mod, "/")
	if contains(ociHosts, host) {
		return true
	}
	h, _, ok := strings.Cut(ociRewrite, "=")
	return ok && h == host
}

type ociClient struct {
	base         *url.URL
	repo         string
	user, secret string
	bearer       string // current token
	push         bool
	hc           *http.Client
	onBytes      func(int) // progress of blob downloads; nil = silent
}

func isLoopback(host string) bool {
	h, _, err := net.SplitHostPort(host)
	if err != nil {
		h = host
	}
	return h == "localhost" || h == "127.0.0.1" || h == "::1"
}

func newOCIClient(host, repo, user, secret string, push bool) (*ociClient, error) {
	base := "https://" + host
	if h, b, ok := strings.Cut(ociRewrite, "="); ok && h == host {
		base = b
	}
	u, err := url.Parse(base)
	if err != nil || u.Host == "" {
		return nil, errorf("bad registry address %q", base)
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && isLoopback(u.Host)) {
		return nil, errorf("the registry %s must use https", host)
	}
	c := &ociClient{base: u, repo: repo, user: user, secret: secret, push: push}
	c.hc = &http.Client{Timeout: 5 * time.Minute, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) > 5 {
			return errorf("too many redirects")
		}
		if req.URL.Scheme != "https" && !(req.URL.Scheme == "http" && isLoopback(req.URL.Host)) {
			return errorf("refusing a redirect to %s: not https", req.URL.Redacted())
		}
		return nil
	}}
	return c, nil
}

// registryToken is the credential from the environment: the variable named by
// envName, else GITHUB_TOKEN, then TSV_REGISTRY_TOKEN. Never from a manifest.
func registryToken(envName string) string {
	names := []string{"GITHUB_TOKEN", "TSV_REGISTRY_TOKEN"}
	if envName != "" {
		names = []string{envName}
	}
	for _, n := range names {
		if v := os.Getenv(n); v != "" {
			return v
		}
	}
	return ""
}

var challengeRe = regexp.MustCompile(`(\w+)="([^"]*)"`)

// do sends one request, answering a 401 challenge once.
func (c *ociClient) do(method, rawURL string, hdr map[string]string, body []byte) (*http.Response, error) {
	for attempt := 0; ; attempt++ {
		var rd io.Reader
		if body != nil {
			rd = bytes.NewReader(body)
		}
		req, err := http.NewRequest(method, rawURL, rd)
		if err != nil {
			return nil, err
		}
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		if c.bearer != "" && req.URL.Host == c.base.Host {
			req.Header.Set("Authorization", "Bearer "+c.bearer)
		}
		resp, err := c.hc.Do(req)
		if err != nil {
			return nil, scrub(err, c.secret)
		}
		if resp.StatusCode != http.StatusUnauthorized || attempt > 0 {
			return resp, nil
		}
		ch := resp.Header.Get("WWW-Authenticate")
		resp.Body.Close()
		if err := c.authenticate(ch); err != nil {
			return nil, err
		}
	}
}

// scrub keeps a secret out of an error text.
func scrub(err error, secret string) error {
	if secret == "" {
		return err
	}
	return errorf("%s", strings.ReplaceAll(err.Error(), secret, "***"))
}

func (c *ociClient) authenticate(challenge string) error {
	scheme, rest, _ := strings.Cut(strings.TrimSpace(challenge), " ")
	if !strings.EqualFold(scheme, "Bearer") {
		return errorf("%s: authentication required (%q is not supported); is the token set?", c.base.Host, scheme)
	}
	p := map[string]string{}
	for _, m := range challengeRe.FindAllStringSubmatch(rest, -1) {
		p[strings.ToLower(m[1])] = m[2]
	}
	realm, err := url.Parse(p["realm"])
	if err != nil || realm.Host == "" {
		return errorf("%s sent an invalid authentication challenge", c.base.Host)
	}
	if realm.Scheme != "https" && !(realm.Scheme == "http" && isLoopback(realm.Host)) {
		return errorf("%s: the token endpoint %s is not https", c.base.Host, realm.Redacted())
	}
	q := realm.Query()
	if p["service"] != "" {
		q.Set("service", p["service"])
	}
	scope := p["scope"]
	if scope == "" {
		scope = "repository:" + c.repo + ":pull"
		if c.push {
			scope += ",push"
		}
	}
	q.Set("scope", scope)
	realm.RawQuery = q.Encode()
	req, err := http.NewRequest("GET", realm.String(), nil)
	if err != nil {
		return err
	}
	// Credentials only go to the registry's own host: a realm elsewhere gets an
	// anonymous request.
	if c.secret != "" && realm.Host == c.base.Host {
		req.SetBasicAuth(c.user, c.secret)
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return scrub(err, c.secret)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		hint := ""
		if c.secret == "" {
			hint = " (no token: set GITHUB_TOKEN or TSV_REGISTRY_TOKEN for private packages)"
		}
		return errorf("%s refused the credentials: HTTP %d%s", c.base.Host, resp.StatusCode, hint)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, ociMaxToken))
	if err != nil {
		return err
	}
	var tok struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	if json.Unmarshal(data, &tok) != nil || tok.Token+tok.AccessToken == "" {
		return errorf("%s sent no token", c.base.Host)
	}
	c.bearer = tok.Token + tok.AccessToken
	return nil
}

func (c *ociClient) url(path string) string { return c.base.String() + "/v2/" + c.repo + path }

func digestOf(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// readLimited reads a body of at most max bytes.
// countBody reports the bytes read from a response body.
type countBody struct {
	io.ReadCloser
	on func(int)
}

func (b countBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.on(n)
	return n, err
}

func readLimited(resp *http.Response, max int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > max {
		return nil, errorf("a response from the registry is larger than %d bytes", max)
	}
	return data, nil
}

func statusErr(what string, resp *http.Response) error {
	msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	return errorf("%s: HTTP %d %s", what, resp.StatusCode, strings.TrimSpace(string(msg)))
}

const ociManifestType = "application/vnd.oci.image.manifest.v1+json"

// exists is a HEAD of a manifest reference or a blob path.
func (c *ociClient) exists(path string) (bool, error) {
	resp, err := c.do("HEAD", c.url(path), map[string]string{"Accept": ociManifestType}, nil)
	if err != nil {
		return false, err
	}
	resp.Body.Close()
	switch resp.StatusCode {
	case 200:
		return true, nil
	case 404:
		return false, nil
	}
	return false, statusErr("HEAD "+path, resp)
}

// putBlob uploads data (monolithic POST + PUT) unless the registry has it.
func (c *ociClient) putBlob(data []byte) error {
	d := digestOf(data)
	if len(data) > ociMaxBlob {
		return errorf("a blob of %d bytes exceeds the %d byte limit", len(data), ociMaxBlob)
	}
	if ok, err := c.exists("/blobs/" + d); err != nil || ok {
		return err
	}
	resp, err := c.do("POST", c.url("/blobs/uploads/"), nil, nil)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != 202 {
		return statusErr("start upload", resp)
	}
	loc, err := c.base.Parse(resp.Header.Get("Location"))
	if err != nil || loc.Host != c.base.Host {
		return errorf("the registry sent a bad upload location")
	}
	q := loc.Query()
	q.Set("digest", d)
	loc.RawQuery = q.Encode()
	resp, err = c.do("PUT", loc.String(), map[string]string{"Content-Type": "application/octet-stream"}, data)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 201 {
		return statusErr("upload "+d, resp)
	}
	return nil
}

// getBlob downloads a blob and checks its digest and size.
func (c *ociClient) getBlob(d string, size int64) ([]byte, error) {
	if size < 0 || size > ociMaxBlob {
		return nil, errorf("blob %s declares %d bytes; the limit is %d", d, size, ociMaxBlob)
	}
	resp, err := c.do("GET", c.url("/blobs/"+d), nil, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, statusErr("GET blob "+d, resp)
	}
	if c.onBytes != nil {
		resp.Body = countBody{resp.Body, c.onBytes}
	}
	data, err := readLimited(resp, size)
	if err != nil {
		return nil, err
	}
	if int64(len(data)) != size || digestOf(data) != d {
		return nil, errorf("blob %s: the content does not match its digest or size", d)
	}
	return data, nil
}

func (c *ociClient) putManifest(ref string, data []byte) error {
	resp, err := c.do("PUT", c.url("/manifests/"+ref), map[string]string{"Content-Type": ociManifestType}, data)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 201 && resp.StatusCode != 200 {
		return statusErr("push manifest "+ref, resp)
	}
	return nil
}

// getManifest returns the manifest bytes of a tag or digest; a digest
// reference is verified.
func (c *ociClient) getManifest(ref string) ([]byte, error) {
	resp, err := c.do("GET", c.url("/manifests/"+ref), map[string]string{"Accept": ociManifestType}, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == 404 {
		return nil, errorf("%s/%s:%s not found in the registry", c.base.Host, c.repo, ref)
	}
	if resp.StatusCode != 200 {
		return nil, statusErr("GET manifest "+ref, resp)
	}
	data, err := readLimited(resp, ociMaxManifest)
	if err != nil {
		return nil, err
	}
	if strings.HasPrefix(ref, "sha256:") && digestOf(data) != ref {
		return nil, errorf("manifest %s: the content does not match its digest", ref)
	}
	return data, nil
}

// tags lists the repository's tags, following Link pagination.
func (c *ociClient) tags() ([]string, error) {
	var out []string
	next := c.url("/tags/list?n=100")
	for page := 0; next != "" && page < 50; page++ {
		resp, err := c.do("GET", next, nil, nil)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode != 200 {
			defer resp.Body.Close()
			return nil, statusErr("list tags", resp)
		}
		data, err := readLimited(resp, ociMaxManifest)
		resp.Body.Close()
		if err != nil {
			return nil, err
		}
		var l struct {
			Tags []string `json:"tags"`
		}
		if json.Unmarshal(data, &l) != nil {
			return nil, errorf("the registry sent a malformed tag list")
		}
		out = append(out, l.Tags...)
		next = ""
		if link := resp.Header.Get("Link"); link != "" {
			if a, _, ok := strings.Cut(strings.TrimPrefix(link, "<"), ">"); ok && strings.Contains(link, `rel="next"`) {
				if u, err := c.base.Parse(a); err == nil && u.Host == c.base.Host {
					next = u.String()
				}
			}
		}
	}
	return out, nil
}
