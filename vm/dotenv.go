package vm

import (
	"os"
	"regexp"
	"strings"
)

// .env files (stage 16a). The parser and the expansion are Go code, shared by
// the dotenv module (through the Dotenv.* natives) and by `tsv run
// --env-file`, which loads files before any TSX-VM code runs.
//
// Syntax, after dotenv: `KEY=value`, an optional `export ` prefix, `KEY: value`,
// `#` comments (a whole line, or after a value), single, double and backtick
// quotes, and a quoted value may span lines. Inside double quotes `\n`, `\r`,
// `\t`, `\"`, `\\` and `\$` are escapes; single and backtick quoted values are
// literal. An unquoted value ends at the first `#` and is trimmed. A line that
// does not match is ignored, as dotenv does. When a key repeats, the last wins.
//
// Expansion, after dotenv-expand: `${NAME}`, `$NAME`, `${NAME:-default}`
// (default when unset or empty) and `${NAME-default}` (default when unset);
// `\$` is a literal `$`. A single-quoted or backtick value is not expanded.

// EnvPair is one parsed variable. Expand says whether `$` is substituted.
type EnvPair struct {
	Key, Value string
	Expand     bool
}

var envLine = regexp.MustCompile("(?m)^[ \t]*(?:export[ \t]+)?([\\w.-]+)(?:[ \t]*=[ \t]*|:[ \t]+)(" +
	"'(?:[^']*)'|\"(?:\\\\.|[^\"\\\\])*\"|`[^`]*`|[^#\\r\\n]*)[ \t]*(?:#[^\\r\\n]*)?$")

// ParseDotenv reads the variables of text in order of first appearance.
func ParseDotenv(text string) []EnvPair { return ParseDotenvFiles([]string{text}) }

// ParseDotenvFiles reads several files in order: a variable of a later file
// replaces the same variable of an earlier one, keeping its position.
func ParseDotenvFiles(texts []string) []EnvPair {
	var out []EnvPair
	index := map[string]int{}
	for _, text := range texts {
		out = parseInto(out, index, text)
	}
	return out
}

func parseInto(out []EnvPair, index map[string]int, text string) []EnvPair {
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	for _, m := range envLine.FindAllStringSubmatch(text, -1) {
		p := EnvPair{Key: m[1], Expand: true}
		raw := strings.TrimSpace(m[2])
		switch {
		case len(raw) >= 2 && raw[0] == '\'' && raw[len(raw)-1] == '\'':
			p.Value, p.Expand = raw[1:len(raw)-1], false
		case len(raw) >= 2 && raw[0] == '`' && raw[len(raw)-1] == '`':
			p.Value, p.Expand = raw[1:len(raw)-1], false
		case len(raw) >= 2 && raw[0] == '"' && raw[len(raw)-1] == '"':
			p.Value = unescapeDouble(raw[1 : len(raw)-1])
		default:
			p.Value = raw
		}
		if i, seen := index[p.Key]; seen {
			out[i] = p
			continue
		}
		index[p.Key] = len(out)
		out = append(out, p)
	}
	return out
}

// unescapeDouble processes the escapes of a double-quoted value. `\$` stays
// as it is so the expansion can tell it from a substitution.
func unescapeDouble(s string) string {
	var sb strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+1 == len(s) {
			sb.WriteByte(s[i])
			continue
		}
		i++
		switch s[i] {
		case 'n':
			sb.WriteByte('\n')
		case 'r':
			sb.WriteByte('\r')
		case 't':
			sb.WriteByte('\t')
		case '"', '\\':
			sb.WriteByte(s[i])
		default:
			sb.WriteByte('\\')
			sb.WriteByte(s[i])
		}
	}
	return sb.String()
}

// Limits of variable expansion in an env file.
const (
	maxDotenvValue = 1 << 20
	maxDotenvTotal = 16 << 20
)

// ExpandDotenv substitutes the variables of pairs and returns each variable's
// own expanded value, in order. lookup reads the target environment. A
// reference `${X}` sees the file's X when override is set or the environment
// has no X, and the environment's X otherwise, which is the value the program
// will really have. A reference to a variable that is being expanded is a
// cycle and an error, except a variable that names itself (`PATH=$PATH:/bin`),
// which reads the environment.
func ExpandDotenv(pairs []EnvPair, lookup func(string) (string, bool), override bool) ([]EnvPair, error) {
	byKey := make(map[string]EnvPair, len(pairs))
	for _, p := range pairs {
		byKey[p.Key] = p
	}
	done := map[string]string{}
	total := 0
	var own func(key string, chain []string) (string, error)
	ref := func(name string, chain []string) (string, bool, error) {
		env, inEnv := lookup(name)
		if _, inFile := byKey[name]; inFile && (override || !inEnv) {
			if len(chain) > 0 && chain[len(chain)-1] == name {
				return env, inEnv, nil // a variable that reads itself reads the environment
			}
			v, err := own(name, chain)
			return v, true, err
		}
		return env, inEnv, nil
	}
	own = func(key string, chain []string) (string, error) {
		if v, ok := done[key]; ok {
			return v, nil
		}
		for i, c := range chain {
			if c == key {
				return "", plainError(KindError, "circular reference in the env file: %s -> %s", strings.Join(chain[i:], " -> "), key)
			}
		}
		p := byKey[key]
		if !p.Expand {
			done[key] = p.Value
			return p.Value, nil
		}
		chain = append(chain, key)
		var sb strings.Builder
		for i := 0; i < len(p.Value); i++ {
			c := p.Value[i]
			if c == '\\' && i+1 < len(p.Value) && p.Value[i+1] == '$' {
				sb.WriteByte('$')
				i++
				continue
			}
			name, dflt, op, n := scanReference(p.Value[i:])
			if c != '$' || n == 0 {
				sb.WriteByte(c)
				continue
			}
			i += n - 1
			v, ok, err := ref(name, chain)
			if err != nil {
				return "", err
			}
			if !ok || (op == ":-" && v == "") {
				v = dflt
			}
			sb.WriteString(v)
			// ${A}${A} nested n times is 2^n: cap each value and the total.
			if sb.Len() > maxDotenvValue || total+sb.Len() > maxDotenvTotal {
				return "", plainError(KindError, "env file: the expanded value of %s is too large (limit %d bytes per value, %d in all)", key, maxDotenvValue, maxDotenvTotal)
			}
		}
		done[key] = sb.String()
		total += len(done[key])
		return done[key], nil
	}
	out := make([]EnvPair, len(pairs))
	for i, p := range pairs {
		v, err := own(p.Key, nil)
		if err != nil {
			return nil, err
		}
		out[i] = EnvPair{Key: p.Key, Value: v}
	}
	return out, nil
}

var refName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*`)

// scanReference reads `$NAME`, `${NAME}`, `${NAME:-d}` or `${NAME-d}` at the
// start of s and returns the name, the default, the operator and the length
// consumed, or 0 when s starts no reference.
func scanReference(s string) (name, dflt, op string, n int) {
	if len(s) > 1 && s[1] == '{' {
		end := strings.IndexByte(s, '}')
		if end < 0 {
			return "", "", "", 0
		}
		body := s[2:end]
		name = refName.FindString(body)
		if name == "" {
			return "", "", "", 0
		}
		switch rest := body[len(name):]; {
		case rest == "":
		case strings.HasPrefix(rest, ":-"):
			op, dflt = ":-", rest[2:]
		case strings.HasPrefix(rest, "-"):
			op, dflt = "-", rest[1:]
		default:
			return "", "", "", 0
		}
		return name, dflt, op, end + 1
	}
	name = refName.FindString(s[1:])
	if name == "" {
		return "", "", "", 0
	}
	return name, "", "", 1 + len(name)
}

// EnvFileDefaults loads --env-file files into the values a program sees when
// the process environment does not define them: the process environment wins
// over files, and a later file wins over an earlier one. Reading a file is the
// user's explicit instruction, so it needs no --allow-read.
func EnvFileDefaults(files []string) (map[string]string, error) {
	texts := make([]string, len(files))
	for i, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		texts[i] = string(b)
	}
	expanded, err := ExpandDotenv(ParseDotenvFiles(texts), os.LookupEnv, false)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(expanded))
	for _, p := range expanded {
		out[p.Key] = p.Value
	}
	return out, nil
}

func init() {
	register(map[string]NativeFunc{
		// Dotenv.parse(texts) answers [key, value, expand, ...] triples; a
		// later text wins over an earlier one.
		"Dotenv.parse": func(_ *Machine, a []Value) (Value, error) {
			var texts []string
			for _, t := range asArr(a[0]).Slots() {
				texts = append(texts, asStr(t))
			}
			var out []Value
			for _, p := range ParseDotenvFiles(texts) {
				flag := "0"
				if p.Expand {
					flag = "1"
				}
				out = append(out, Str(p.Key), Str(p.Value), Str(flag))
			}
			return Ref(&Array{Elems: out}), nil
		},
		// Dotenv.expand(triples, existing, fileFirst) answers [key, value, ...].
		// existing is the target's [name, value, ...] pairs, or null to read the
		// process environment through the permission gate.
		"Dotenv.expand": func(m *Machine, a []Value) (Value, error) {
			var pairs []EnvPair
			flat := asArr(a[0]).Slots()
			for i := 0; i+2 < len(flat); i += 3 {
				pairs = append(pairs, EnvPair{Key: asStr(flat[i]), Value: asStr(flat[i+1]), Expand: strictEqual(flat[i+2], Str("1"))})
			}
			var gateErr error
			lookup := func(name string) (string, bool) {
				if ex, ok := tryArr(a[1]); ok {
					for i := 0; i+1 < ex.Len(); i += 2 {
						if strictEqual(ex.At(i), Str(name)) {
							return asStr(ex.At(i + 1)), true
						}
					}
					return "", false
				}
				if err := m.host.CheckEnv(name); err != nil {
					gateErr = err
					return "", false
				}
				return m.host.lookupEnv(name)
			}
			expanded, err := ExpandDotenv(pairs, lookup, asBool(a[2]))
			if gateErr != nil {
				return Null, gateErr
			}
			if err != nil {
				return Null, err
			}
			out := &Array{}
			for _, p := range expanded {
				out.Elems = append(out.Elems, Str(p.Key), Str(p.Value))
			}
			return Ref(out), nil
		},
	}, true)
}

func init() {
	register(map[string]NativeFunc{
		// Logger.kind classifies a log argument (stdlib/modules/logger.tsv).
		"Logger.kind": func(_ *Machine, a []Value) (Value, error) {
			switch kindOf(a[0]) {
			case KindString:
				return Ref(&Array{Elems: []Value{Str("s"), a[0]}}), nil
			case KindObject:
				if x := asObj(a[0]); isError(x.Shape) {
					return Ref(&Array{Elems: []Value{Str("e"), Str(x.str("name")), Str(x.str("message")), Str(x.str("stack"))}}), nil
				}
				return Ref(&Array{Elems: []Value{Str("o")}}), nil
			}
			// A number, boolean, null or array has no fields to merge.
			return Ref(&Array{Elems: []Value{Str("p")}}), nil
		},
	}, true)
}
