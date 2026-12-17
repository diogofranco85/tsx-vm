package ucol

import (
	"testing"

	"golang.org/x/text/collate"
	"golang.org/x/text/language"
)

// TestMatchesXText: the reduced collator answers as golang.org/x/text/collate
// does, for every tailored locale, option set and a spread of strings.
func TestMatchesXText(t *testing.T) {
	words := []string{"", "a", "A", "b", "á", "à", "z", "ä", "ö", "å", "ñ", "n", "o", "ø", "æ", "ß", "ss", "10", "2", "a1", "a10", "a2", "résumé", "resume", "Résumé", "ch", "cz", "ll", "lz", "こ", "さ", "カ", "か", "б", "а", "я", "中", "文", "한", "a b", "ab", "a-b", "ǆ", "ĳ", "ij", "Ω", "α", "ש", "ك"}
	for _, id := range []string{"en", "pt-BR", "es", "fr", "de", "it", "ja", "zh", "ru", "sv", "pl", "da", "tr", "cs", "hu", "de-u-co-phonebk", "zh-u-co-stroke", "zh-Hant", "ko", "ar", "th", "und", "en-u-kn-true", "fr-u-kb-true"} {
		tag := language.Make(id)
		for _, opt := range [][2][]any{{nil, nil}, {{collate.Loose}, {Loose}}, {{collate.IgnoreCase}, {IgnoreCase}}, {{collate.Numeric}, {Numeric}}} {
			var xo []collate.Option
			for _, o := range opt[0] {
				xo = append(xo, o.(collate.Option))
			}
			var mo []Option
			for _, o := range opt[1] {
				mo = append(mo, o.(Option))
			}
			x, m := collate.New(tag, xo...), New(tag, mo...)
			for _, a := range words {
				for _, b := range words {
					if g, w := m.CompareString(a, b), x.CompareString(a, b); g != w {
						t.Fatalf("%s %v: %q vs %q = %d, x/text %d", id, opt[1], a, b, g, w)
					}
				}
			}
		}
	}
}

func TestMatchesXTextCodePoints(t *testing.T) {
	for _, id := range []string{"en", "sv", "zh", "ja"} {
		tag := language.Make(id)
		x, m := collate.New(tag), New(tag)
		prev := ""
		for r := rune(0x20); r < 0x30000; r += 37 {
			s := string(r)
			if g, w := m.CompareString(prev, s), x.CompareString(prev, s); g != w {
				t.Fatalf("%s: %U vs %q = %d, x/text %d", id, r, prev, g, w)
			}
			prev = s
		}
	}
}
