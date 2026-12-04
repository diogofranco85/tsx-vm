package main

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// docBlock is a ```tsv block of a /** */ comment: Line is the line of its
// opening fence (1-based), Code the lines inside it with the comment margin
// removed, and First the line number of Code[0].
type docBlock struct {
	Line  int
	First int
	Code  []string
}

// docBlocks finds the ```tsv blocks inside /** */ comments of a source file.
func docBlocks(src string) []docBlock {
	var out []docBlock
	var cur *docBlock
	inDoc := false
	for i, raw := range strings.Split(src, "\n") {
		n := i + 1
		line := strings.TrimSpace(raw)
		if !inDoc {
			if strings.HasPrefix(line, "/**") {
				inDoc = true
			}
		}
		if !inDoc {
			continue
		}
		text := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(strings.TrimPrefix(line, "/**")), "*"), " ")
		if strings.HasPrefix(line, "/**") {
			text = strings.TrimSpace(strings.TrimPrefix(line, "/**"))
		}
		closes := strings.HasSuffix(line, "*/")
		if closes {
			text = strings.TrimSpace(strings.TrimSuffix(text, "*/"))
		}
		switch {
		case cur == nil && text == "```tsv":
			cur = &docBlock{Line: n, First: n + 1}
		case cur != nil && text == "```":
			out = append(out, *cur)
			cur = nil
		case cur != nil:
			cur.Code = append(cur.Code, text)
		}
		if closes {
			inDoc, cur = false, nil
		}
	}
	return out
}

// docSource turns a block into a program for the test runner. Rule: a line
// that starts with `//=>` asserts the printed form (what console.log shows) of
// the expression on the line above it; every other line is ordinary code, and
// its output is not compared. The assertions are collected and checked at the
// end, so one wrong line does not hide the rest.
func docSource(b docBlock, name, file string) (string, error) {
	code := append([]string(nil), b.Code...)
	for i, l := range code {
		want, ok := strings.CutPrefix(strings.TrimSpace(l), "//=>")
		if !ok {
			continue
		}
		at := fmt.Sprintf("%s:%d:1: ", file, b.First+i)
		if i == 0 {
			return "", errors.New(at + "`//=>` must follow an expression, and there is no line above it")
		}
		expr := strings.TrimSuffix(strings.TrimSpace(code[i-1]), ";")
		if prev := strings.TrimSpace(code[i-1]); expr == "" || strings.HasPrefix(prev, "//") || docStatement.MatchString(prev) {
			return "", errors.New(at + "`//=>` must follow an expression")
		}
		code[i-1] = "__tsvtest.docEq(" + expr + ", " + strconv.Quote(strings.TrimSpace(want)) + ", " + strconv.Itoa(b.First+i) + ")"
		code[i] = ""
	}
	return strings.Join(code, "\n") + "\nimport * as __tsvtest from \"tsv:test\"\n" +
		"__tsvtest.test(" + strconv.Quote(name) + ", () => { __tsvtest.docCheck() })\nawait __tsvtest.runAll()\n", nil
}

// docStatement matches a line that is a declaration, not an expression.
var docStatement = regexp.MustCompile(`^(const|let|var|function|class|interface|type|enum|import|export|if|for|while|return|throw)\b`)

var docPos = regexp.MustCompile(`^doctest\.tsv:(\d+):`)

// docError puts a compile error of a doctest at the documented file and line:
// the block's code starts at line b.First, and its lines keep their numbers.
func docError(msg, file string, b docBlock) string {
	return docPos.ReplaceAllStringFunc(msg, func(m string) string {
		n, _ := strconv.Atoi(docPos.FindStringSubmatch(m)[1])
		return fmt.Sprintf("%s:%d:", file, b.First+n-1)
	})
}
