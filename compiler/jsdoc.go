package compiler

import (
	"strings"
	"unicode/utf8"
)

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

// docSet is what docComments found: the comments by declaration name, where
// each starts, and the `@packageDocumentation` comment, which documents the
// module and is attached to no declaration.
type docSet struct {
	text map[[2]int]string
	at   map[[2]int][2]int
	pkg  string
	// pkgAt is where the package comment starts.
	pkgAt [2]int
}

// docComments pairs the line and column of each declaration name with the text
// of the nearest `/** */` comment before the declaration, with only comments
// and whitespace between them. A comment followed by something that is not a
// declaration is recorded under that token and never read.
func docComments(toks []Token, comments []Comment) docSet {
	var out docSet
	for _, c := range comments {
		if !isDocComment(c) || c.Before >= len(toks) {
			continue
		}
		if strings.Contains(c.Text, "@packageDocumentation") && out.pkg == "" {
			out.pkg, out.pkgAt = c.Text, [2]int{c.Line, c.Col}
			continue
		}
		// the nearest one wins: later comments with the same Before overwrite
		t := toks[docName(toks, c.Before)]
		if out.text == nil {
			out.text, out.at = map[[2]int]string{}, map[[2]int][2]int{}
		}
		out.text[[2]int{t.Line, t.Col}] = c.Text
		out.at[[2]int{t.Line, t.Col}] = [2]int{c.Line, c.Col}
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

// Doc is a parsed documentation comment, in the TSDoc format (tsdoc.org) with
// the JSDoc spellings the standard library used before still accepted.
type Doc struct {
	Summary, Remarks, Returns, DefaultValue string
	Params, TypeParams                      []DocParam
	Throws, See                             []string
	// Examples keep their line breaks and indentation.
	Examples []string
	// Deprecated is set by `@deprecated`, whose optional reason is
	// DeprecatedText.
	Deprecated     bool
	DeprecatedText string
	// Modifiers are the modifier tags written, without the `@`, in order.
	Modifiers []string
	// Package is set by `@packageDocumentation`.
	Package bool
	// Tags are the block tags not listed above, verbatim, in order.
	Tags []DocTag
	// inherit lists the `{@inheritDoc X}` targets ("" for the bare form).
	inherit []string
}

// DocParam is one `@param name - description` or `@typeParam`.
type DocParam struct{ Name, Text string }

// DocTag is a tag this package does not interpret.
type DocTag struct{ Name, Text string }

// docBlockTags are the block tags, by lower-case name. The JSDoc spellings map
// to the TSDoc tag.
var docBlockTags = map[string]string{
	"param": "param", "arg": "param", "argument": "param", "typeparam": "typeParam",
	"returns": "returns", "return": "returns", "remarks": "remarks", "example": "example",
	"throws": "throws", "throw": "throws", "see": "see", "deprecated": "deprecated",
	"defaultvalue": "defaultValue", "privateremarks": "privateRemarks",
}

// docModifierTags are the modifier tags, by lower-case name.
var docModifierTags = map[string]string{
	"public": "public", "internal": "internal", "alpha": "alpha", "beta": "beta",
	"experimental": "experimental", "readonly": "readonly", "override": "override",
	"sealed": "sealed", "virtual": "virtual", "eventproperty": "eventProperty",
	"packagedocumentation": "packageDocumentation",
}

// docLine is a line of a comment without its gutter. Row counts lines from
// the first of the comment and Col is the rune column (0-based) of Text.
type docLine struct {
	Text     string
	Row, Col int
}

// docLines removes the `/**`, the `*/` and the leading ` * ` of each line.
func docLines(raw string) []docLine {
	raw = strings.TrimSuffix(strings.TrimPrefix(raw, "/**"), "*/")
	var out []docLine
	for row, l := range strings.Split(strings.ReplaceAll(raw, "\r", ""), "\n") {
		skip := 0
		if row == 0 {
			skip = 3
		}
		rest := strings.TrimLeft(l, " \t")
		if strings.HasPrefix(rest, "*") {
			rest = strings.TrimPrefix(rest[1:], " ")
		} else {
			rest = strings.TrimPrefix(l, " ")
		}
		col := skip + utf8.RuneCountInString(l[:len(l)-len(rest)])
		out = append(out, docLine{strings.TrimRight(rest, " \t"), row, col})
	}
	return out
}

// blockTag is the tag a line starts, if it does, with the text after it.
func blockTag(l string) (name, rest string, ok bool) {
	if !strings.HasPrefix(l, "@") || len(l) < 2 || l[1] == ' ' {
		return "", "", false
	}
	name, rest, _ = strings.Cut(l, " ")
	return name[1:], rest, true
}

// ParseDoc parses a `/** ... */` comment: the leading ` * ` gutter is removed,
// the text before the first tag is the summary.
func ParseDoc(raw string) *Doc {
	d := &Doc{}
	var summary, body []string
	var tag string
	flush := func() {
		if tag != "" {
			d.addTag(tag, body)
		}
		tag, body = "", nil
	}
	fence := false
	for _, dl := range docLines(raw) {
		l := dl.Text
		if strings.HasPrefix(strings.TrimSpace(l), "```") {
			fence = !fence
		}
		if name, rest, ok := blockTag(l); ok && !fence {
			flush()
			tag, body = name, []string{rest}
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
	d.collectInherit()
	return d
}

func (d *Doc) addTag(tag string, body []string) {
	text := strings.TrimSpace(strings.Join(body, "\n"))
	if m, ok := docModifierTags[strings.ToLower(tag)]; ok {
		if m == "packageDocumentation" {
			d.Package = true
		} else {
			d.Modifiers = append(d.Modifiers, m)
		}
		return
	}
	switch docBlockTags[strings.ToLower(tag)] {
	case "param":
		d.Params = append(d.Params, splitParam(text))
	case "typeParam":
		d.TypeParams = append(d.TypeParams, splitParam(text))
	case "returns":
		d.Returns = strings.TrimSpace(dropType(text))
	case "throws":
		d.Throws = append(d.Throws, strings.TrimSpace(dropType(text)))
	case "see":
		d.See = append(d.See, text)
	case "remarks":
		d.Remarks = text
	case "defaultValue":
		d.DefaultValue = text
	case "privateRemarks":
		// never shown
	case "example":
		// the first line follows the tag; the rest keep their indentation
		d.Examples = append(d.Examples, strings.Trim(strings.Join(body, "\n"), "\n"))
	case "deprecated":
		d.Deprecated, d.DeprecatedText = true, text
	default:
		d.Tags = append(d.Tags, DocTag{tag, text})
	}
}

// splitParam reads `name - text`, `name text` and `{type} [name=1] text`.
func splitParam(text string) DocParam {
	text = strings.TrimSpace(dropType(text))
	name, desc, _ := strings.Cut(text, " ")
	name, _, _ = strings.Cut(strings.Trim(name, "[]"), "=")
	desc = strings.TrimSpace(desc)
	if desc == "-" {
		desc = ""
	}
	return DocParam{name, strings.TrimSpace(strings.TrimPrefix(desc, "- "))}
}

// dropType removes a JSDoc `{type}` prefix: types come from the signature.
func dropType(s string) string {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "{") || strings.HasPrefix(s, "{@") {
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

// --- inline tags ---

// inlineTag is a `{@name body}` found in a text.
type inlineTag struct {
	Start, End int // byte offsets, End after the `}`
	Name, Body string
	Closed     bool
}

// inlineTags finds the inline tags of s, outside code fences and code spans.
func inlineTags(s string) []inlineTag {
	var out []inlineTag
	fence, span := false, false
	for i := 0; i < len(s); i++ {
		if i == 0 || s[i-1] == '\n' {
			if strings.HasPrefix(strings.TrimLeft(s[i:], " \t"), "```") {
				fence = !fence
				if n := strings.IndexByte(s[i:], '\n'); n >= 0 {
					i += n
				} else {
					i = len(s)
				}
				continue
			}
		}
		switch {
		case fence:
		case s[i] == '`':
			span = !span
		case !span && strings.HasPrefix(s[i:], "{@"):
			t := inlineTag{Start: i, End: len(s)}
			j := strings.IndexByte(s[i:], '}')
			body := s[i+2:]
			if j >= 0 {
				t.End, t.Closed = i+j+1, true
				body = s[i+2 : i+j]
			}
			t.Name, t.Body, _ = strings.Cut(body, " ")
			if k := strings.IndexAny(t.Name, "\n\t"); k >= 0 {
				t.Name, t.Body = t.Name[:k], t.Name[k+1:]+" "+t.Body
			}
			t.Body = strings.TrimSpace(t.Body)
			out = append(out, t)
			i = t.End - 1
		}
	}
	return out
}

// splitLink splits a link body into its target and display text.
func splitLink(body string) (target, text string) {
	if t, x, ok := strings.Cut(body, "|"); ok {
		return strings.TrimSpace(t), strings.TrimSpace(x)
	}
	t, x, _ := strings.Cut(strings.TrimSpace(body), " ")
	return t, strings.TrimSpace(x)
}

// isURL reports whether a link target is a web address.
func isURL(s string) bool { return strings.Contains(s, "://") }

// validRef reports whether s is a declaration reference: `Name` or `A.b.c`.
func validRef(s string) bool {
	if s == "" {
		return false
	}
	for _, p := range strings.Split(s, ".") {
		if p == "" || p[0] >= '0' && p[0] <= '9' {
			return false
		}
		for _, r := range p {
			if !(r == '_' || r == '$' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r > 127) {
				return false
			}
		}
	}
	return true
}

// linkFn turns a declaration reference into a URL; false if it names nothing
// with a location.
type linkFn func(ref string) (string, bool)

// renderInline replaces the inline tags of s: `{@link}` becomes a markdown
// link (or code when the name has no location), `{@inheritDoc}` and
// `{@label}` vanish and an unknown inline tag stays as written.
func renderInline(s string, link linkFn) string {
	var b strings.Builder
	last := 0
	for _, t := range inlineTags(s) {
		if !t.Closed {
			continue
		}
		b.WriteString(s[last:t.Start])
		last = t.End
		switch strings.ToLower(t.Name) {
		case "link", "linkcode", "linkplain":
			target, text := splitLink(t.Body)
			switch {
			case target == "":
				b.WriteString(s[t.Start:t.End])
			case isURL(target):
				if text == "" {
					text = target
				}
				b.WriteString("[" + text + "](" + target + ")")
			default:
				label := "`" + target + "`"
				if text != "" {
					label = text
				}
				if u, ok := resolveLink(link, target); ok {
					b.WriteString("[" + label + "](" + u + ")")
				} else {
					b.WriteString(label)
				}
			}
		case "inheritdoc", "label":
		default:
			b.WriteString(s[t.Start:t.End])
		}
	}
	return b.String() + s[last:]
}

// collectInherit records the `{@inheritDoc X}` tags of the summary and remarks.
func (d *Doc) collectInherit() {
	for _, s := range []string{d.Summary, d.Remarks} {
		for _, t := range inlineTags(s) {
			if t.Closed && strings.EqualFold(t.Name, "inheritDoc") {
				d.inherit = append(d.inherit, t.Body)
			}
		}
	}
}

// fillFrom copies into d what d lacks and o has: `{@inheritDoc}`.
func (d *Doc) fillFrom(o *Doc) {
	if strings.TrimSpace(renderInline(d.Summary, nil)) == "" {
		d.Summary = o.Summary
	}
	if d.Remarks == "" {
		d.Remarks = o.Remarks
	}
	if d.Returns == "" {
		d.Returns = o.Returns
	}
	if len(d.Params) == 0 {
		d.Params = o.Params
	}
	if len(d.TypeParams) == 0 {
		d.TypeParams = o.TypeParams
	}
	if len(d.Throws) == 0 {
		d.Throws = o.Throws
	}
	if len(d.Examples) == 0 {
		d.Examples = o.Examples
	}
	if len(d.See) == 0 {
		d.See = o.See
	}
	if d.DefaultValue == "" {
		d.DefaultValue = o.DefaultValue
	}
	if !d.Deprecated {
		d.Deprecated, d.DeprecatedText = o.Deprecated, o.DeprecatedText
	}
}

// Markdown renders the comment for an editor, without resolving declaration
// references.
func (d *Doc) Markdown() string { return d.markdown(nil) }

// markdown renders the comment: the deprecation first, then summary,
// modifiers, remarks, parameters, returns, throws, default value, examples
// and see. link resolves `{@link Name}`.
func (d *Doc) markdown(link linkFn) string {
	in := func(s string) string { return renderInline(s, link) }
	var parts []string
	if d.Deprecated {
		s := "**Deprecated**"
		if d.DeprecatedText != "" {
			s += ": " + in(d.DeprecatedText)
		}
		parts = append(parts, s)
	}
	if s := strings.TrimSpace(in(d.Summary)); s != "" {
		parts = append(parts, s)
	}
	if len(d.Modifiers) > 0 {
		var m []string
		for _, x := range d.Modifiers {
			m = append(m, "`@"+x+"`")
		}
		parts = append(parts, strings.Join(m, " "))
	}
	if d.Remarks != "" {
		parts = append(parts, in(d.Remarks))
	}
	list := func(title string, ps []DocParam) {
		if len(ps) == 0 {
			return
		}
		var b strings.Builder
		b.WriteString("**" + title + "**")
		for _, p := range ps {
			b.WriteString("\n- `" + p.Name + "`")
			if p.Text != "" {
				b.WriteString(" — " + strings.ReplaceAll(in(p.Text), "\n", " "))
			}
		}
		parts = append(parts, b.String())
	}
	list("Type parameters", d.TypeParams)
	list("Parameters", d.Params)
	if d.Returns != "" {
		parts = append(parts, "**Returns**: "+in(d.Returns))
	}
	for _, t := range d.Throws {
		parts = append(parts, "**Throws**: "+in(t))
	}
	if d.DefaultValue != "" {
		parts = append(parts, "**Default value**: "+in(d.DefaultValue))
	}
	for _, e := range d.Examples {
		if strings.Contains(e, "```") {
			parts = append(parts, "**Example**\n"+e)
		} else {
			parts = append(parts, "**Example**\n```tsv\n"+e+"\n```")
		}
	}
	for _, s := range d.See {
		parts = append(parts, "**See**: "+in(s))
	}
	for _, t := range d.Tags {
		parts = append(parts, strings.TrimSpace("**@"+t.Name+"** "+in(t.Text)))
	}
	return strings.Join(parts, "\n\n")
}

// --- lint ---

// docItem is something in a comment the language server checks: a `param` or
// `typeParam` name, a `link` target, an `unknown` tag or a `malformed` inline
// tag (Msg). Row and Col are relative to the comment.
type docItem struct {
	Kind      string
	Row, Col  int
	EndCol    int
	Name, Msg string
}

var docTagNames = func() []string {
	var out []string
	for _, m := range []map[string]string{docBlockTags, docModifierTags} {
		for _, v := range m {
			out = append(out, v)
		}
	}
	return out
}()

// closestTag is the known tag nearest to name, or "".
func closestTag(name string) string {
	best, bd := "", 3
	for _, k := range docTagNames {
		if d := editDistance(strings.ToLower(name), strings.ToLower(k)); d < bd || d == bd && best != "" && k < best {
			best, bd = k, d
		}
	}
	return best
}

// lintDoc lists what a language server checks in a comment.
func lintDoc(raw string) []docItem {
	var out []docItem
	lines := docLines(raw)
	var text strings.Builder
	starts := make([]int, len(lines))
	fence := false
	for i, dl := range lines {
		starts[i] = text.Len()
		text.WriteString(dl.Text + "\n")
		l := dl.Text
		if strings.HasPrefix(strings.TrimSpace(l), "```") {
			fence = !fence
		}
		name, rest, ok := blockTag(l)
		if !ok || fence {
			continue
		}
		low := strings.ToLower(name)
		canon := docBlockTags[low]
		_, isMod := docModifierTags[low]
		tagEnd := dl.Col + 1 + utf8.RuneCountInString(name)
		switch {
		case canon == "param" || canon == "typeParam":
			r := strings.TrimSpace(dropType(rest))
			if w, _, _ := strings.Cut(r, " "); w != "" {
				w, _, _ = strings.Cut(strings.Trim(w, "[]"), "=")
				c := dl.Col + utf8.RuneCountInString(l[:strings.Index(l, w)])
				out = append(out, docItem{Kind: canon, Row: dl.Row, Col: c, EndCol: c + utf8.RuneCountInString(w), Name: w})
			}
		case canon == "" && !isMod:
			msg := "unknown tag @" + name
			if c := closestTag(name); c != "" {
				msg += "; did you mean @" + c + "?"
			}
			out = append(out, docItem{Kind: "unknown", Row: dl.Row, Col: dl.Col, EndCol: tagEnd, Msg: msg})
		}
	}
	s := text.String()
	pos := func(off int) (row, col int) {
		i := len(starts) - 1
		for i > 0 && starts[i] > off {
			i--
		}
		return lines[i].Row, lines[i].Col + utf8.RuneCountInString(s[starts[i]:off])
	}
	for _, t := range inlineTags(s) {
		row, col := pos(t.Start)
		end := col + utf8.RuneCountInString(s[t.Start:min(t.End, strings.IndexByte(s[t.Start:]+"\n", '\n')+t.Start)])
		item := docItem{Row: row, Col: col, EndCol: end}
		switch low := strings.ToLower(t.Name); {
		case !t.Closed:
			item.Kind, item.Msg = "malformed", "unclosed {@"+t.Name+"} tag"
		case low == "link" || low == "linkcode" || low == "linkplain":
			target, _ := splitLink(t.Body)
			switch {
			case target == "":
				item.Kind, item.Msg = "malformed", "{@link} without a target"
			case isURL(target):
				continue
			case !validRef(target):
				item.Kind, item.Msg = "malformed", "malformed {@link} target '"+target+"'"
			default:
				item.Kind, item.Name = "link", target
			}
		case low == "inheritdoc" || low == "label":
			continue
		default:
			item.Kind, item.Msg = "malformed", "unknown inline tag {@"+t.Name+"}"
		}
		out = append(out, item)
	}
	return out
}

func resolveLink(link linkFn, ref string) (string, bool) {
	if link == nil || !validRef(ref) {
		return "", false
	}
	return link(ref)
}
