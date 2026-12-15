package compiler

import "strings"

// Documentation comments (spec/lsp.md). The lexer already keeps every comment
// apart from the tokens; docComments pairs each `/** ... */` with the name of
// the declaration it precedes, by position, so no AST node changes and the
// bytecode cannot depend on a comment. Only the language server reads them.

// docModifiers are the words that may precede a declaration's name; one counts
// as a modifier only when another word, a string or `*` follows it.
var docModifiers = map[string]bool{
	"native": true, "declare": true, "abstract": true, "final": true, "static": true,
	"public": true, "private": true, "protected": true, "readonly": true, "override": true,
	"internal": true, "type": true, "trait": true, "get": true, "set": true, "extension": true,
}

// isDocComment reports whether c is a `/** ... */` block (not `/**/`).
func isDocComment(c Comment) bool {
	return c.Block && len(c.Text) >= 5 && strings.HasPrefix(c.Text, "/**") && !strings.HasPrefix(c.Text, "/***")
}

// docComments maps the line and column of each declaration name to the text of
// the nearest `/** */` comment before the declaration, with only comments and
// whitespace between them. A comment followed by something that is not a
// declaration is recorded under that token and never read.
func docComments(toks []Token, comments []Comment) map[[2]int]string {
	var out map[[2]int]string
	for _, c := range comments {
		if !isDocComment(c) || c.Before >= len(toks) {
			continue
		}
		// the nearest one wins: later comments with the same Before overwrite
		t := toks[docName(toks, c.Before)]
		if out == nil {
			out = map[[2]int]string{}
		}
		out[[2]int{t.Line, t.Col}] = c.Text
	}
	return out
}

// docName is the index of the name token of the declaration starting at i.
func docName(toks []Token, i int) int {
	word := func(j int) bool {
		return j < len(toks) && (toks[j].Kind == TokIdent || toks[j].Kind >= KwLet && toks[j].Kind <= KwYield)
	}
	for i < len(toks)-1 {
		t := toks[i]
		switch {
		case t.Kind == PuncAt: // a decorator: @a.b(args)
			j := i + 1
			for j < len(toks) && (toks[j].Kind == TokIdent || toks[j].Kind == PuncDot) {
				j++
			}
			if j < len(toks) && toks[j].Kind == PuncLParen {
				for depth := 0; j < len(toks)-1; j++ {
					if toks[j].Kind == PuncLParen {
						depth++
					} else if toks[j].Kind == PuncRParen {
						if depth--; depth == 0 {
							j++
							break
						}
					}
				}
			}
			i = j
		case t.Kind == KwExport || t.Kind == KwDefault || t.Kind == KwAsync || t.Kind == KwFunction ||
			t.Kind == KwClass || t.Kind == KwInterface || t.Kind == KwEnum || t.Kind == KwConst || t.Kind == KwLet,
			t.Kind == PuncStar && i > 0:
			if t.Kind == KwConst && !(word(i+1) || toks[i+1].Kind == PuncStar) {
				return i
			}
			i++
		case t.Kind == TokString && i > 0 && toks[i-1].Text == "native":
			i++
		case t.Kind == TokIdent && docModifiers[t.Text] && (word(i+1) || toks[i+1].Kind == TokString || toks[i+1].Kind == PuncStar):
			i++
		default:
			return i
		}
	}
	return i
}

// Doc is a parsed documentation comment.
type Doc struct {
	Summary string
	Params  []DocParam
	Returns string
	Throws  []string
	See     []string
	// Examples keep their line breaks and indentation.
	Examples []string
	// Deprecated is set by `@deprecated`, whose optional reason is
	// DeprecatedText.
	Deprecated     bool
	DeprecatedText string
	// Tags are the tags not listed above, verbatim, in order.
	Tags []DocTag
}

// DocParam is one `@param name description`.
type DocParam struct{ Name, Text string }

// DocTag is a tag this package does not interpret.
type DocTag struct{ Name, Text string }

// ParseDoc parses a `/** ... */` comment: the leading ` * ` gutter is removed,
// the text before the first tag is the summary.
func ParseDoc(raw string) *Doc {
	raw = strings.TrimPrefix(raw, "/**")
	raw = strings.TrimSuffix(raw, "*/")
	var lines []string
	for _, l := range strings.Split(strings.ReplaceAll(raw, "\r", ""), "\n") {
		t := strings.TrimLeft(l, " \t")
		if strings.HasPrefix(t, "*") {
			t = strings.TrimPrefix(t[1:], " ")
		} else {
			t = strings.TrimPrefix(l, " ")
		}
		lines = append(lines, strings.TrimRight(t, " \t"))
	}
	d := &Doc{}
	var summary []string
	var tag string
	var body []string
	flush := func() {
		if tag != "" {
			d.addTag(tag, body)
		}
		tag, body = "", nil
	}
	fence := false
	for _, l := range lines {
		if strings.HasPrefix(strings.TrimSpace(l), "```") {
			fence = !fence
		}
		if !fence && strings.HasPrefix(l, "@") && len(l) > 1 && l[1] != ' ' {
			flush()
			name, rest, _ := strings.Cut(l, " ")
			tag, body = name[1:], []string{rest}
			continue
		}
		if tag != "" {
			body = append(body, l)
		} else {
			summary = append(summary, l)
		}
	}
	flush()
	d.Summary = strings.TrimSpace(strings.Join(summary, "\n"))
	return d
}

func (d *Doc) addTag(tag string, body []string) {
	text := strings.TrimSpace(strings.Join(body, "\n"))
	switch tag {
	case "param", "arg", "argument":
		text = strings.TrimSpace(dropType(text))
		name, desc, _ := strings.Cut(text, " ")
		name = strings.Trim(name, "[]")
		d.Params = append(d.Params, DocParam{name, strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(desc), "- "))})
	case "returns", "return":
		d.Returns = strings.TrimSpace(dropType(text))
	case "throws", "throw":
		d.Throws = append(d.Throws, strings.TrimSpace(dropType(text)))
	case "see":
		d.See = append(d.See, text)
	case "example":
		// the first line follows the tag; the rest keep their indentation
		d.Examples = append(d.Examples, strings.Trim(strings.Join(body, "\n"), "\n"))
	case "deprecated":
		d.Deprecated, d.DeprecatedText = true, text
	default:
		d.Tags = append(d.Tags, DocTag{tag, text})
	}
}

// dropType removes a JSDoc `{type}` prefix: types come from the signature.
func dropType(s string) string {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "{") {
		return s
	}
	depth := 0
	for i, r := range s {
		if r == '{' {
			depth++
		} else if r == '}' {
			if depth--; depth == 0 {
				return s[i+1:]
			}
		}
	}
	return s
}

// Param is the description of the parameter called name, or "".
func (d *Doc) Param(name string) string {
	for _, p := range d.Params {
		if p.Name == name {
			return p.Text
		}
	}
	return ""
}

// Markdown renders the comment for an editor.
func (d *Doc) Markdown() string {
	var parts []string
	if d.Deprecated {
		s := "**Deprecated**"
		if d.DeprecatedText != "" {
			s += ": " + d.DeprecatedText
		}
		parts = append(parts, s)
	}
	if d.Summary != "" {
		parts = append(parts, d.Summary)
	}
	if len(d.Params) > 0 {
		var b strings.Builder
		b.WriteString("**Parameters**")
		for _, p := range d.Params {
			b.WriteString("\n- `" + p.Name + "`")
			if p.Text != "" {
				b.WriteString(" — " + strings.ReplaceAll(p.Text, "\n", " "))
			}
		}
		parts = append(parts, b.String())
	}
	if d.Returns != "" {
		parts = append(parts, "**Returns**: "+d.Returns)
	}
	for _, t := range d.Throws {
		parts = append(parts, "**Throws**: "+t)
	}
	for _, e := range d.Examples {
		if strings.Contains(e, "```") {
			parts = append(parts, "**Example**\n"+e)
		} else {
			parts = append(parts, "**Example**\n```tsv\n"+e+"\n```")
		}
	}
	for _, s := range d.See {
		parts = append(parts, "**See**: "+s)
	}
	for _, t := range d.Tags {
		parts = append(parts, strings.TrimSpace("**@"+t.Name+"** "+t.Text))
	}
	return strings.Join(parts, "\n\n")
}
