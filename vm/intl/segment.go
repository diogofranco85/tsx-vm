package intl

import (
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

// ResolveSegmenter is the constructor of Intl.Segmenter.
func ResolveSegmenter(locales, opts []string, def string) (string, error) {
	r, err := Resolve(locales, def)
	if err != nil {
		return "", err
	}
	in := input{pairs(opts), "Segmenter"}
	g, err := in.str("granularity", []string{"grapheme", "word", "sentence"}, "grapheme")
	if err != nil {
		return "", err
	}
	var out pairs
	out.set("locale", r.Base)
	out.set("granularity", g)
	return encode(out), nil
}

// Segment cuts s into segments; the result is [segment, UTF-16 index,
// wordLike("true"|"false"|"")] triples.
func Segment(spec, s string) []string {
	gran := decode(spec).val("granularity")
	var cuts []int // byte offsets where a segment starts, then len(s)
	switch gran {
	case "word":
		cuts = wordCuts(s)
	case "sentence":
		cuts = sentenceCuts(s)
	default:
		cuts = graphemeCuts(s)
	}
	var out []string
	idx := 0
	for i := 0; i+1 < len(cuts); i++ {
		seg := s[cuts[i]:cuts[i+1]]
		if seg == "" {
			continue
		}
		wl := ""
		if gran == "word" {
			wl = "false"
			for _, r := range seg {
				if unicode.IsLetter(r) || unicode.IsDigit(r) {
					wl = "true"
					break
				}
			}
		}
		out = append(out, seg, itoa(idx), wl)
		for _, r := range seg {
			idx += len(utf16.Encode([]rune{r}))
		}
	}
	return out
}

func itoa(n int) string { return pad(n, 1) }

func isExtend(r rune) bool {
	return unicode.In(r, unicode.Mn, unicode.Me, unicode.Mc) || r == 0x200D || r == 0x200C ||
		0x1F3FB <= r && r <= 0x1F3FF || 0xFE00 <= r && r <= 0xFE0F || 0xE0020 <= r && r <= 0xE007F
}

func isPict(r rune) bool {
	return 0x1F000 <= r && r <= 0x1FAFF || 0x2600 <= r && r <= 0x27BF || 0x2190 <= r && r <= 0x21FF && (r == 0x21A9 || r == 0x21AA || r <= 0x2199 && r >= 0x2194) ||
		r == 0xA9 || r == 0xAE || r == 0x203C || r == 0x2049 || r == 0x2122 || r == 0x2139 || 0x2B05 <= r && r <= 0x2B55 || r == 0x3030 || r == 0x303D || r == 0x3297 || r == 0x3299
}

func hangul(r rune) byte {
	switch {
	case 0x1100 <= r && r <= 0x115F || 0xA960 <= r && r <= 0xA97C:
		return 'L'
	case 0x1160 <= r && r <= 0x11A7 || 0xD7B0 <= r && r <= 0xD7C6:
		return 'V'
	case 0x11A8 <= r && r <= 0x11FF || 0xD7CB <= r && r <= 0xD7FB:
		return 'T'
	case 0xAC00 <= r && r <= 0xD7A3:
		if (r-0xAC00)%28 == 0 {
			return 'a' // LV
		}
		return 'b' // LVT
	}
	return 0
}

func isRI(r rune) bool { return 0x1F1E6 <= r && r <= 0x1F1FF }

// graphemeCuts is UAX #29 extended grapheme clusters, without the rare
// Prepend and the Indic conjunct rule.
func graphemeCuts(s string) []int {
	cuts := []int{0}
	var prev rune = -1
	var prevH byte
	ri := 0
	zwjPict := false // pict ZWJ* seen so far in this cluster
	for i := 0; i < len(s); {
		r, w := utf8.DecodeRuneInString(s[i:])
		join := false
		h := hangul(r)
		switch {
		case prev < 0:
		case prev == '\r' && r == '\n':
			join = true
		case prev == '\r' || prev == '\n' || unicode.IsControl(prev) && prev != 0x200D:
		case r == '\r' || r == '\n' || unicode.IsControl(r):
		case isExtend(r):
			join = true
		case prev == 0x200D && zwjPict && isPict(r):
			join = true
		case isRI(prev) && isRI(r) && ri%2 == 1:
			join = true
		case prevH != 0 && h != 0:
			switch prevH {
			case 'L':
				join = h == 'L' || h == 'V' || h == 'a' || h == 'b'
			case 'a', 'V':
				join = h == 'V' || h == 'T'
			case 'b', 'T':
				join = h == 'T'
			}
		}
		if !join {
			if i > 0 {
				cuts = append(cuts, i)
			}
			ri, zwjPict = 0, false
		}
		if isRI(r) {
			ri++
		}
		if isPict(r) {
			zwjPict = true
		} else if r != 0x200D && !isExtend(r) {
			zwjPict = false
		}
		prev, prevH = r, h
		i += w
	}
	return append(cuts, len(s))
}

// wordClass classifies a cluster by its first rune.
func wordClass(r rune) byte {
	switch {
	case r == '\r' || r == '\n' || r == 0x0B || r == 0x0C || r == 0x85 || r == 0x2028 || r == 0x2029:
		return 'n'
	case r == ' ' || r == '\t' || r == 0x3000 || unicode.Is(unicode.Zs, r) && r != 0xA0 && r != 0x202F:
		return 's'
	case r == '\'' || r == '’' || r == '.' || r == 0x2024:
		return 'q' // MidNumLet and single quote
	case r == ':' || r == '·' || r == 0x387:
		return 'm' // MidLetter
	case r == ',' || r == ';' || r == 0x37E:
		return 'u' // MidNum
	case r == '_':
		return 'x'
	case unicode.IsDigit(r):
		return 'd'
	case unicode.Is(unicode.Katakana, r):
		return 'k'
	case unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r):
		return 'c'
	case unicode.IsLetter(r) || unicode.In(r, unicode.Mn):
		return 'a'
	}
	return 'p'
}

// wordCuts is a simplified UAX #29 word segmentation: letters, digits and
// ExtendNumLet join, with the mid-letter and mid-number rules; spaces join;
// each Han or Hiragana character stands alone (ICU uses a dictionary).
func wordCuts(s string) []int {
	g := graphemeCuts(s)
	n := len(g) - 1
	cls := make([]byte, n)
	for i := 0; i < n; i++ {
		r, _ := utf8.DecodeRuneInString(s[g[i]:])
		cls[i] = wordClass(r)
	}
	cuts := []int{0}
	for i := 1; i < n; i++ {
		a, b := cls[i-1], cls[i]
		join := false
		switch {
		case a == 'a' && (b == 'a' || b == 'd' || b == 'x'), a == 'd' && (b == 'd' || b == 'a' || b == 'x'),
			a == 'x' && (b == 'a' || b == 'd' || b == 'x' || b == 'k'), a == 'k' && (b == 'k' || b == 'x'):
			join = true
		case a == 's' && b == 's':
			join = true
		case (a == 'q' || a == 'm') && b == 'a' && i >= 2 && cls[i-2] == 'a':
			join = true
		case a == 'a' && (b == 'q' || b == 'm') && i+1 < n && cls[i+1] == 'a':
			join = true
		case (a == 'q' || a == 'u') && b == 'd' && i >= 2 && cls[i-2] == 'd':
			join = true
		case a == 'd' && (b == 'q' || b == 'u') && i+1 < n && cls[i+1] == 'd':
			join = true
		case s[g[i-1]] == '\r' && s[g[i]] == '\n':
			join = true
		}
		if !join {
			cuts = append(cuts, g[i])
		}
	}
	return append(cuts, len(s))
}

// sentenceCuts is a simplified UAX #29 sentence segmentation.
func sentenceCuts(s string) []int {
	rs := []rune(s)
	offs := make([]int, len(rs)+1)
	o := 0
	for i, r := range rs {
		offs[i] = o
		o += utf8.RuneLen(r)
	}
	offs[len(rs)] = len(s)
	cuts := []int{0}
	isClose := func(r rune) bool {
		return unicode.In(r, unicode.Ps, unicode.Pe, unicode.Pi, unicode.Pf) || r == '"' || r == '\''
	}
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		switch {
		case r == '\n' || r == 0x2029 || r == 0x85 || r == '\r':
			if r == '\r' && i+1 < len(rs) && rs[i+1] == '\n' {
				i++
			}
			cuts = append(cuts, offs[i+1])
		case r == '!' || r == '?' || r == '。' || r == '！' || r == '？' || r == '…' || r == '.':
			j := i + 1
			for j < len(rs) && (rs[j] == '.' || rs[j] == '!' || rs[j] == '?') {
				j++
			}
			for j < len(rs) && isClose(rs[j]) {
				j++
			}
			k := j
			for k < len(rs) && (unicode.IsSpace(rs[k]) && rs[k] != '\n' && rs[k] != '\r' && rs[k] != 0x2029) {
				k++
			}
			if r == '.' && j == i+1 {
				// ATerm: no break before a lowercase letter or digit, nor in "U.S"
				if k < len(rs) && (unicode.IsLower(rs[k]) || unicode.IsDigit(rs[k]) && k == j) {
					i = j - 1
					continue
				}
				if k == j && k < len(rs) && i > 0 && unicode.IsLetter(rs[i-1]) && unicode.IsUpper(rs[k]) {
					i = j - 1
					continue
				}
			}
			if k >= len(rs) {
				i = len(rs)
				continue
			}
			if k == j && !unicode.IsSpace(rs[j-1]) && r != '。' && r != '！' && r != '？' && !(r == '!' || r == '?') {
				i = j - 1
				continue
			}
			cuts = append(cuts, offs[k])
			i = k - 1
		}
	}
	if cuts[len(cuts)-1] != len(s) {
		cuts = append(cuts, len(s))
	}
	// drop duplicate cuts
	out := cuts[:1]
	for _, c := range cuts[1:] {
		if c != out[len(out)-1] {
			out = append(out, c)
		}
	}
	return out
}
