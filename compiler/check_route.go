package compiler

import (
	"strings"
)

// Typed route parameters (stage 37, the router of tsv:http). A route written as
// a string literal, "/orgs/:org/users/:id?", fixes the type of ctx.params at
// compile time: `$params<R>` is the object type { org: string; id: string |
// null }, and `$cat<A, B>` is the literal "A" followed by "B" (a group prefix
// then a route). Both exist only for the library, like `$awaited`.

// routeParam is one parameter of a route literal.
type routeParam struct {
	name     string
	optional bool
}

// splitRoute splits a route on "/", except inside a constraint: parentheses,
// bracket classes and backslash escapes keep their slashes.
func splitRoute(route string) []string {
	var segs []string
	from := 0
	for i := 0; i < len(route); i++ {
		switch route[i] {
		case '/':
			segs = append(segs, route[from:i])
			from = i + 1
		case '(':
			if end := skipConstraint(route, i); end > 0 {
				i = end - 1
			}
		case '\\':
			i++
		}
	}
	return append(segs, route[from:])
}

// skipConstraint returns the index after the ")" that closes the "(" at s[i],
// or -1 when it is never closed.
func skipConstraint(s string, i int) int {
	depth, inClass := 0, false
	for ; i < len(s); i++ {
		switch c := s[i]; {
		case c == '\\':
			i++
		case inClass:
			inClass = c != ']'
		case c == '[':
			inClass = true
		case c == '(':
			depth++
		case c == ')':
			if depth--; depth == 0 {
				return i + 1
			}
		}
	}
	return -1
}

// routeParams lists the parameters of a route pattern, or says what is wrong.
// The grammar is the runtime's (stdlib/modules/http.tsv): segments split by
// "/", each static text, ":name", ":name(regex)", ":name?", ":name(regex)?" or,
// last, "*name".
func routeParams(route string) ([]routeParam, string) {
	var out []routeParam
	segs := splitRoute(route)
	for i, seg := range segs {
		switch {
		case strings.HasPrefix(seg, ":"):
			name, rest := seg[1:], ""
			if j := strings.IndexAny(name, "(?"); j >= 0 {
				name, rest = name[:j], name[j:]
			}
			if !routeName(name) {
				return nil, "invalid parameter name in segment \"" + seg + "\""
			}
			if strings.HasPrefix(rest, "(") {
				end := skipConstraint(rest, 0)
				if end < 0 {
					return nil, "unclosed constraint in segment \"" + seg + "\""
				}
				rest = rest[end:]
			}
			opt := false
			switch rest {
			case "":
			case "?":
				opt = true
				if i != len(segs)-1 {
					return nil, "optional parameter \":" + name + "?\" is only allowed as the last segment"
				}
			default:
				return nil, "unexpected text after the parameter in segment \"" + seg + "\""
			}
			out = append(out, routeParam{name, opt})
		case strings.HasPrefix(seg, "*"):
			if !routeName(seg[1:]) {
				return nil, "a catch-all needs a name, as in \"*rest\""
			}
			if i != len(segs)-1 {
				return nil, "the catch-all \"" + seg + "\" is only allowed as the last segment"
			}
			out = append(out, routeParam{seg[1:], false})
		case strings.ContainsAny(seg, ":*"):
			return nil, "a parameter must be a whole segment, found \"" + seg + "\""
		}
	}
	seen := map[string]bool{}
	for _, p := range out {
		if seen[p.name] {
			return nil, "duplicate parameter name \"" + p.name + "\""
		}
		seen[p.name] = true
	}
	return out, ""
}

func routeName(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		if !(r == '_' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || i > 0 && r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}

// routeLiteral reads a string literal type argument.
func (c *checker) routeLiteral(n *TypeNode) (string, error) {
	t, err := c.resolve(n)
	if err != nil {
		return "", err
	}
	if !t.IsLiteral() || t.litBase() != TypeString || t.lit().enum != nil {
		return "", c.errAt(n.Pos, "a route must be a string literal so that its parameters can be typed, found %s", t)
	}
	return t.lit().str, nil
}

// resolveRoute resolves `$params<R>` and `$cat<A, B>`.
func (c *checker) resolveRoute(tn *TypeNode) (Type, error) {
	if tn.Name == "$cat" {
		a, err := c.routeLiteral(tn.Args[0])
		if err != nil {
			return TypeInvalid, err
		}
		b, err := c.routeLiteral(tn.Args[1])
		if err != nil {
			return TypeInvalid, err
		}
		return literalType(litInfo{base: TypeString, str: a + b}), nil
	}
	route, err := c.routeLiteral(tn.Args[0])
	if err != nil {
		return TypeInvalid, err
	}
	ps, bad := routeParams(route)
	if bad != "" {
		return TypeInvalid, c.errAt(tn.Args[0].Pos, "invalid route %q: %s", route, bad)
	}
	ms := make([]member, len(ps))
	for i, p := range ps {
		ms[i] = member{Name: p.name, Type: TypeString}
		if p.optional {
			ms[i].Type = TypeString.OrNull()
		}
	}
	return ObjectOf(ms), nil
}

// routeParamsCall checks `routeParams<R>(map)`, which only the library may
// write: the object `{ name: paramReq(map, "name"), ... }` of type $params<R>.
// paramReq and paramOpt are functions of the library module that read the map
// of path parameters the router matched.
func (c *checker) routeParamsCall(call *Call) (Type, error) {
	t, err := c.resolve(&TypeNode{Pos: call.TypeArgs[0].Pos, Name: "$params", Args: call.TypeArgs})
	if err != nil {
		return TypeInvalid, err
	}
	route, _ := c.routeLiteral(call.TypeArgs[0])
	ps, _ := routeParams(route)
	lit := &ObjectLit{Pos: call.Pos}
	for _, p := range ps {
		fn := "paramReq"
		if p.optional {
			fn = "paramOpt"
		}
		lit.Props = append(lit.Props, ObjProp{Name: p.name, NamePos: call.Pos, Value: &Call{Pos: call.Pos,
			Callee: &Ident{Pos: call.Pos, Name: fn},
			Args:   []Expr{call.Args[0], &StringLit{Pos: call.Pos, Value: p.name}}}})
	}
	if _, err := c.expect(lit, t); err != nil {
		return TypeInvalid, err
	}
	c.info.Desugar[call] = lit
	return t, nil
}
