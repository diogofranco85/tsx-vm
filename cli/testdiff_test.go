package main

import "testing"

func TestLineDiff(t *testing.T) {
	got := lineDiff("a\nb\nc", "a\nx\nc", false)
	if want := "  a\n- b\n+ x\n  c"; got != want {
		t.Errorf("got %q want %q", got, want)
	}
	if got := lineDiff("a", "a", false); got != "  a" {
		t.Errorf("equal inputs: %q", got)
	}
	if got := lineDiff("a", "b", true); got != "\x1b[32m- a\x1b[0m\n\x1b[31m+ b\x1b[0m" {
		t.Errorf("color: %q", got)
	}
}

func TestDocBlocks(t *testing.T) {
	src := "/**\n * text\n * ```tsv\n * f(1)\n * //=> 2\n * ```\n */\nfunction f() {}\n// ```tsv\n// no\n// ```\n"
	bs := docBlocks(src)
	if len(bs) != 1 || bs[0].Line != 3 || bs[0].First != 4 || len(bs[0].Code) != 2 || bs[0].Code[0] != "f(1)" {
		t.Errorf("blocks: %+v", bs)
	}
}
