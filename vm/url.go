package vm

import (
	"fmt"
	"strconv"
	"strings"
)

// URL parsing (stage 16a): the WHATWG basic URL parser for the schemes
// programs use. URL and URLSearchParams are written in TSX-VM
// (stdlib/modules/url.tsv) over Url.parse, which returns the serialized
// components.
//
// Differences from the standard, all on inputs that are rare in programs:
//   - hosts are ASCII only: a non-ASCII host is an "Invalid URL" instead of
//     being converted with IDNA/punycode;
//   - IPv4 numbers in hex/octal/short forms ("0x7f.1") are not normalized, and
//     an IPv6 address is lowercased but not compressed;
//   - the `file:` scheme handles `file:///path` and `file://host/path`, not
//     Windows drive letters.
//
// ponytail: add IDNA (golang.org/x/net/idna is not an allowed dependency) and
// the IPv4/IPv6 parsers when a program needs them.

type parsedURL struct {
	scheme, user, pass, host, port string
	hasHost                        bool
	path                           string // pathname, already serialized
	opaque                         bool   // a path that is not a list of segments (mailto:, data:)
	query, frag                    *string
}

var specialPorts = map[string]string{"http": "80", "https": "443", "ws": "80", "wss": "443", "ftp": "21", "file": ""}

func isSpecial(scheme string) bool { _, ok := specialPorts[scheme]; return ok }

// percent-encode sets, as predicates on a byte.
func c0Set(c byte) bool       { return c <= 0x1f || c > 0x7e }
func fragmentSet(c byte) bool { return c0Set(c) || strings.IndexByte(" \"<>`", c) >= 0 }
func querySet(c byte) bool    { return c0Set(c) || strings.IndexByte(" \"#<>", c) >= 0 }
func specialQuerySet(c byte) bool {
	return querySet(c) || c == '\''
}
func pathSet(c byte) bool { return querySet(c) || strings.IndexByte("?`{}", c) >= 0 }
func userinfoSet(c byte) bool {
	return pathSet(c) || strings.IndexByte("/:;=@[\\]^|", c) >= 0
}

func pctEncode(s string, in func(byte) bool) string {
	var sb strings.Builder
	for i := 0; i < len(s); i++ {
		if in(s[i]) {
			fmt.Fprintf(&sb, "%%%02X", s[i])
		} else {
			sb.WriteByte(s[i])
		}
	}
	return sb.String()
}

// parseURL parses input against an optional base.
func parseURL(input string, base *parsedURL) (*parsedURL, bool) {
	input = strings.TrimFunc(input, func(r rune) bool { return r <= 0x20 })
	input = strings.NewReplacer("\t", "", "\n", "", "\r", "").Replace(input)
	u := &parsedURL{}
	rest := input
	// scheme
	if i := schemeEnd(input); i > 0 {
		u.scheme = strings.ToLower(input[:i])
		rest = input[i+1:]
	} else {
		if base == nil {
			return nil, false
		}
		return relativeURL(input, base)
	}
	special := isSpecial(u.scheme)
	// a special URL accepts "\" as "/", and a relative reference to the base
	// of the same scheme ("http:foo") resolves against it.
	if special {
		rest = strings.ReplaceAll(rest, "\\", "/")
		if base != nil && base.scheme == u.scheme && !strings.HasPrefix(rest, "/") && u.scheme != "file" {
			return relativeURL(rest, base)
		}
	}
	switch {
	case u.scheme == "file":
		u.hasHost = true
		if strings.HasPrefix(rest, "//") {
			rest = rest[2:]
			end := strings.IndexAny(rest, "/?#")
			if end < 0 {
				end = len(rest)
			}
			u.host = strings.ToLower(rest[:end])
			if u.host == "localhost" {
				u.host = ""
			}
			rest = rest[end:]
		}
	case special, strings.HasPrefix(rest, "//"):
		rest = strings.TrimLeft(rest, "/")
		if !special {
			rest = input[len(u.scheme)+3:]
		}
		end := strings.IndexAny(rest, "/?#")
		if end < 0 {
			end = len(rest)
		}
		if !u.parseAuthority(rest[:end], special) {
			return nil, false
		}
		rest = rest[end:]
		u.hasHost = true
	case !strings.HasPrefix(rest, "/"):
		// An opaque path (mailto:, data:) is kept as written, apart from
		// the C0 control encoding; it is not split into segments.
		u.opaque = true
		tail := tailStart(rest)
		u.path = pctEncode(rest[:tail], c0Set)
		rest = rest[tail:]
		u.splitQueryFragment(rest, special)
		return u, true
	}
	u.splitTail(rest, special)
	return u, true
}

// schemeEnd is the index of the ':' that ends a scheme, or -1.
func schemeEnd(s string) int {
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z':
		case i > 0 && (c >= '0' && c <= '9' || c == '+' || c == '-' || c == '.'):
		case c == ':' && i > 0:
			return i
		default:
			return -1
		}
	}
	return -1
}

func tailStart(s string) int {
	if i := strings.IndexAny(s, "?#"); i >= 0 {
		return i
	}
	return len(s)
}

// parseAuthority reads user:pass@host:port.
func (u *parsedURL) parseAuthority(auth string, special bool) bool {
	if at := strings.LastIndexByte(auth, '@'); at >= 0 {
		cred := auth[:at]
		auth = auth[at+1:]
		user, pass, _ := strings.Cut(cred, ":")
		u.user, u.pass = pctEncode(user, userinfoSet), pctEncode(pass, userinfoSet)
	}
	host, port := auth, ""
	if strings.HasPrefix(auth, "[") {
		end := strings.IndexByte(auth, ']')
		if end < 0 {
			return false
		}
		host = strings.ToLower(auth[:end+1])
		if tail := auth[end+1:]; tail != "" {
			if tail[0] != ':' {
				return false
			}
			port = tail[1:]
		}
	} else if i := strings.LastIndexByte(auth, ':'); i >= 0 {
		host, port = auth[:i], auth[i+1:]
	}
	if port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 0 || n > 65535 || strings.ContainsAny(port, "+-") {
			return false
		}
		port = strconv.Itoa(n)
		if port == specialPorts[u.scheme] {
			port = ""
		}
		u.port = port
	}
	if !strings.HasPrefix(host, "[") {
		host = pctDecode(host)
		for i := 0; i < len(host); i++ {
			if host[i] >= 0x80 || strings.IndexByte(" #%/:<>?@[\\]^|\x00", host[i]) >= 0 || host[i] <= 0x1f {
				return false
			}
		}
		if special {
			host = strings.ToLower(host)
		}
	}
	if host == "" && special && u.scheme != "file" {
		return false
	}
	u.host = host
	return true
}

func pctDecode(s string) string {
	if !strings.Contains(s, "%") {
		return s
	}
	var sb strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s)+0 && isHex(s[i+1]) && isHex(s[i+2]) {
			n, _ := strconv.ParseUint(s[i+1:i+3], 16, 8)
			sb.WriteByte(byte(n))
			i += 2
			continue
		}
		sb.WriteByte(s[i])
	}
	return sb.String()
}

func isHex(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
}

// splitTail reads path, query and fragment from the text after the authority.
func (u *parsedURL) splitTail(rest string, special bool) {
	rest = u.splitQueryFragment(rest, special)
	u.path = normalizePath(rest, special, u.hasHost)
}

// splitQueryFragment stores the query and fragment of rest and returns what
// precedes them.
func (u *parsedURL) splitQueryFragment(rest string, special bool) string {
	if i := strings.IndexByte(rest, '#'); i >= 0 {
		f := pctEncode(rest[i+1:], fragmentSet)
		u.frag = &f
		rest = rest[:i]
	}
	if i := strings.IndexByte(rest, '?'); i >= 0 {
		set := querySet
		if special {
			set = specialQuerySet
		}
		q := pctEncode(rest[i+1:], set)
		u.query = &q
		rest = rest[:i]
	}
	return rest
}

// normalizePath resolves "." and ".." segments and encodes each segment. An
// empty path of a special URL is "/".
func normalizePath(p string, special, _ bool) string {
	if p == "" {
		if special {
			return "/"
		}
		return ""
	}
	segs := strings.Split(p, "/")
	if segs[0] == "" {
		segs = segs[1:]
	}
	var out []string
	for i, s := range segs {
		last := i == len(segs)-1
		switch strings.ToLower(s) {
		case ".", "%2e":
			if last {
				out = append(out, "")
			}
		case "..", ".%2e", "%2e.", "%2e%2e":
			if len(out) > 0 {
				out = out[:len(out)-1]
			}
			if last {
				out = append(out, "")
			}
		default:
			out = append(out, pctEncode(s, pathSet))
		}
	}
	return "/" + strings.Join(out, "/")
}

// relativeURL resolves a reference without a scheme against base.
func relativeURL(ref string, base *parsedURL) (*parsedURL, bool) {
	if base.opaque && !strings.HasPrefix(ref, "#") {
		return nil, false
	}
	special := isSpecial(base.scheme)
	if special {
		ref = strings.ReplaceAll(ref, "\\", "/")
	}
	u := &parsedURL{scheme: base.scheme, user: base.user, pass: base.pass, host: base.host, port: base.port,
		hasHost: base.hasHost, path: base.path, opaque: base.opaque, query: base.query}
	switch {
	case strings.HasPrefix(ref, "//"):
		rest := ref[2:]
		end := strings.IndexAny(rest, "/?#")
		if end < 0 {
			end = len(rest)
		}
		u.user, u.pass, u.port = "", "", ""
		if !u.parseAuthority(rest[:end], special) {
			return nil, false
		}
		u.hasHost = true
		u.query = nil
		u.splitTail(rest[end:], special)
	case strings.HasPrefix(ref, "/"):
		u.query = nil
		u.splitTail(ref, special)
	case ref == "":
		// the base without its fragment
	case ref[0] == '?':
		u.query = nil
		u.splitTail(ref, special)
		u.path = base.path
	case ref[0] == '#':
		u.splitTail(ref, special)
		u.path, u.query = base.path, base.query
	default:
		u.query = nil
		dir := base.path[:strings.LastIndexByte(base.path, '/')+1]
		u.splitTail(dir+ref, special)
	}
	return u, true
}

// href serializes u.
func (u *parsedURL) href() string {
	var sb strings.Builder
	sb.WriteString(u.scheme + ":")
	if u.hasHost {
		sb.WriteString("//")
		if u.user != "" || u.pass != "" {
			sb.WriteString(u.user)
			if u.pass != "" {
				sb.WriteString(":" + u.pass)
			}
			sb.WriteString("@")
		}
		sb.WriteString(u.hostport())
	}
	sb.WriteString(u.path)
	if u.query != nil {
		sb.WriteString("?" + *u.query)
	}
	if u.frag != nil {
		sb.WriteString("#" + *u.frag)
	}
	return sb.String()
}

func (u *parsedURL) hostport() string {
	if u.port != "" {
		return u.host + ":" + u.port
	}
	return u.host
}

func (u *parsedURL) origin() string {
	if isSpecial(u.scheme) && u.scheme != "file" {
		return u.scheme + "://" + u.hostport()
	}
	return "null"
}

func init() {
	register(map[string]NativeFunc{
		// Url.parse(input, base) answers [href, protocol, username, password,
		// host, hostname, port, pathname, search, hash, origin].
		"Url.parse": func(m *Machine, a []Value) (Value, error) {
			var base *parsedURL
			if b, ok := tryStr(a[1]); ok {
				var good bool
				if base, good = parseURL(b, nil); !good {
					return Null, invalidURL(asStr(a[0]))
				}
			}
			u, ok := parseURL(asStr(a[0]), base)
			if !ok {
				return Null, invalidURL(asStr(a[0]))
			}
			search, hash := "", ""
			if u.query != nil && *u.query != "" {
				search = "?" + *u.query
			}
			if u.frag != nil && *u.frag != "" {
				hash = "#" + *u.frag
			}
			out := &Array{Elems: []Value{Str(u.href()), Str(u.scheme + ":"), Str(u.user), Str(u.pass), Str(u.hostport()), Str(u.host), Str(u.port), Str(u.path), Str(search), Str(hash), Str(u.origin())}}
			return Ref(out), nil
		},
		"Url.encodeForm": func(_ *Machine, a []Value) (Value, error) {
			return Str(formEncode(asStr(a[0]))), nil
		},
		"Url.decodeForm": func(_ *Machine, a []Value) (Value, error) {
			s, _ := decodeUTF8([]byte(pctDecode(strings.ReplaceAll(asStr(a[0]), "+", " "))), false)
			return Str(s), nil
		},
	}, true)
}

func invalidURL(input string) error {
	return plainError(KindTypeError, "Invalid URL: %s", quoteJS(input))
}

// formEncode is the application/x-www-form-urlencoded serializer: everything
// but ASCII alphanumerics and *-._ is percent-encoded and a space is '+'.
func formEncode(s string) string {
	var sb strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("*-._", c) >= 0:
			sb.WriteByte(c)
		case c == ' ':
			sb.WriteByte('+')
		default:
			fmt.Fprintf(&sb, "%%%02X", c)
		}
	}
	return sb.String()
}
