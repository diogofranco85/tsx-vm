package compiler

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"
)

// Configuration files (tsv.config.json, tsv.package.json) are read with the
// standard JSON decoder. JSONC is handled by blanking comments and trailing
// commas first, so every byte keeps its offset and a decoder error maps back
// to the right file:line:col.

// blankJSONC replaces comments and trailing commas with spaces (newlines are
// kept). An unterminated block comment is an error at its start.
func blankJSONC(file, src string) (string, error) {
	b := []byte(src)
	inStr := false
	for i := 0; i < len(b); i++ {
		c := b[i]
		switch {
		case inStr:
			if c == '\\' {
				i++
			} else if c == '"' {
				inStr = false
			}
		case c == '"':
			inStr = true
		case c == '/' && i+1 < len(b) && b[i+1] == '/':
			for ; i < len(b) && b[i] != '\n'; i++ {
				b[i] = ' '
			}
		case c == '/' && i+1 < len(b) && b[i+1] == '*':
			end := strings.Index(string(b[i+2:]), "*/")
			if end < 0 {
				line, col := lineCol(src, i)
				return "", newError(file, line, col, "unterminated comment")
			}
			for j := i; j < i+2+end+2; j++ {
				if b[j] != '\n' {
					b[j] = ' '
				}
			}
			i += 2 + end + 1
		}
	}
	inStr = false
	for i := 0; i < len(b); i++ {
		c := b[i]
		switch {
		case inStr:
			if c == '\\' {
				i++
			} else if c == '"' {
				inStr = false
			}
		case c == '"':
			inStr = true
		case c == ',':
			j := i + 1
			for j < len(b) && (b[j] == ' ' || b[j] == '\t' || b[j] == '\n' || b[j] == '\r') {
				j++
			}
			if j < len(b) && (b[j] == '}' || b[j] == ']') {
				b[i] = ' '
			}
		}
	}
	return string(b), nil
}

// lineCol converts a byte offset of src to a 1-based line and column.
func lineCol(src string, off int) (int, int) {
	off = min(max(off, 0), len(src))
	line := 1 + strings.Count(src[:off], "\n")
	col := 1 + utf8.RuneCountInString(src[strings.LastIndex(src[:off], "\n")+1:off])
	return line, col
}

// decodeJSON parses src into v. With jsonc, comments and trailing commas are
// allowed. Errors carry file:line:col.
func decodeJSON(file, src string, jsonc bool, v any) error {
	text := src
	if jsonc {
		var err error
		if text, err = blankJSONC(file, src); err != nil {
			return err
		}
	}
	err := json.Unmarshal([]byte(text), v)
	var syn *json.SyntaxError
	var typ *json.UnmarshalTypeError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &syn):
		line, col := lineCol(src, int(syn.Offset)-1)
		return newError(file, line, col, "%s", syn.Error())
	case errors.As(err, &typ):
		line, col := lineCol(src, int(typ.Offset)-1)
		return newError(file, line, col, "invalid value for %q: found a JSON %s", typ.Field, typ.Value)
	}
	return newError(file, 1, 1, "%s", err.Error())
}

// keyOffset is where the quoted key first appears in src, 0 when it does not.
func keyOffset(src, key string) int { return max(strings.Index(src, `"`+key+`"`), 0) }

// keyErr is an error positioned at the key.
func keyErr(file, src, key, format string, args ...any) error {
	line, col := lineCol(src, keyOffset(src, key))
	return newError(file, line, col, format, args...)
}

// rejectUnknownKeys reports the first key of the JSON object `obj` that is
// not in known, with a "did you mean" when one is close. where names the
// object ("compilerOptions").
// ponytail: the key is located by its first quoted occurrence in the file, so
// a duplicate spelling elsewhere can point at the wrong line; exact key
// offsets would need a tokenizing decoder.
func rejectUnknownKeys(file, src string, keys map[string]json.RawMessage, known []string, where string) error {
	var bad []string
	for k := range keys {
		if !contains(known, k) {
			bad = append(bad, k)
		}
	}
	if len(bad) == 0 {
		return nil
	}
	sort.Slice(bad, func(i, j int) bool { return keyOffset(src, bad[i]) < keyOffset(src, bad[j]) })
	k := bad[0]
	line, col := lineCol(src, keyOffset(src, k))
	hint := "known keys: " + strings.Join(known, ", ")
	if near := closest(k, known); near != "" {
		hint = fmt.Sprintf("did you mean %q?", near)
	}
	return newError(file, line, col, "unknown %s key %q; %s", where, k, hint)
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// closest is the name in known within a small edit distance of s, or "".
func closest(s string, known []string) string {
	best, bestD := "", 3
	for _, k := range known {
		if d := editDistance(strings.ToLower(s), strings.ToLower(k)); d < bestD {
			best, bestD = k, d
		}
	}
	return best
}

func editDistance(a, b string) int {
	prev := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur := make([]int, len(b)+1)
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(b)]
}

// errorf is fmt.Errorf under a name that reads as "a message", for the
// resolver's errors that callers wrap with a position.
func errorf(format string, args ...any) error { return fmt.Errorf(format, args...) }
