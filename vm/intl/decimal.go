package intl

import (
	"math"
	"math/big"
	"strconv"
	"strings"
)

// dec is a decimal number: the value is 0.d1d2d3... x 10^e. d has no leading
// or trailing zeros; an empty d is zero.
type dec struct {
	neg bool
	d   []byte
	e   int
	// special is "", "nan" or "inf".
	special string
}

func decFromFloat(x float64) dec {
	switch {
	case math.IsNaN(x):
		return dec{special: "nan"}
	case math.IsInf(x, 0):
		return dec{special: "inf", neg: x < 0}
	}
	neg := math.Signbit(x)
	if x == 0 {
		return dec{neg: neg}
	}
	s := strconv.FormatFloat(math.Abs(x), 'e', -1, 64) // d.ddde+xx
	mant, exp, _ := strings.Cut(s, "e")
	ex, _ := strconv.Atoi(exp)
	return trimDec(dec{neg: neg, d: []byte(strings.Replace(mant, ".", "", 1)), e: ex + 1})
}

func decFromBig(b *big.Int) dec {
	s := b.String()
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	if s == "0" {
		return dec{}
	}
	return trimDec(dec{neg: neg, d: []byte(s), e: len(s)})
}

func trimDec(x dec) dec {
	i := 0
	for i < len(x.d) && x.d[i] == '0' {
		i++
		x.e--
	}
	x.d = x.d[i:]
	j := len(x.d)
	for j > 0 && x.d[j-1] == '0' {
		j--
	}
	x.d = x.d[:j]
	if len(x.d) == 0 {
		x.e = 0
	}
	return x
}

func (x dec) zero() bool { return len(x.d) == 0 && x.special == "" }

// shift multiplies by 10^n.
func (x dec) shift(n int) dec {
	if !x.zero() && x.special == "" {
		x.e += n
	}
	return x
}

// roundAt keeps the first n digits (n may be <= 0) and rounds the rest by mode.
func (x dec) roundAt(n int, mode string) dec {
	if len(x.d) == 0 || n >= len(x.d) {
		return x
	}
	keep := n
	if keep < 0 {
		keep = 0
	}
	rest := x.d[keep:]
	// cmp: -1 below half, 0 exactly half, 1 above half, of the discarded part.
	cmp := -1
	if n >= 0 {
		switch {
		case rest[0] > '5':
			cmp = 1
		case rest[0] == '5':
			cmp = 0
			if len(rest) > 1 {
				cmp = 1
			}
		}
	}
	up := false
	switch mode {
	case "ceil":
		up = !x.neg
	case "floor":
		up = x.neg
	case "expand":
		up = true
	case "trunc":
	case "halfCeil":
		up = cmp > 0 || cmp == 0 && !x.neg
	case "halfFloor":
		up = cmp > 0 || cmp == 0 && x.neg
	case "halfTrunc":
		up = cmp > 0
	case "halfEven":
		up = cmp > 0 || cmp == 0 && keep > 0 && (x.d[keep-1]-'0')%2 == 1
	default: // halfExpand
		up = cmp >= 0
	}
	out := dec{neg: x.neg, e: x.e}
	if !up {
		out.d = append([]byte(nil), x.d[:keep]...)
		return trimDec(out)
	}
	if keep == 0 { // rounds up to one unit of the last kept place
		out.d = []byte{'1'}
		out.e = x.e - n + 1
		return out
	}
	d := append([]byte(nil), x.d[:keep]...)
	i := keep - 1
	for ; i >= 0; i-- {
		if d[i] == '9' {
			d[i] = '0'
			continue
		}
		d[i]++
		break
	}
	if i < 0 {
		d = append([]byte{'1'}, d...)
		out.e++
	}
	out.d = d
	return trimDec(out)
}

func (x dec) roundFrac(frac int, mode string) dec { return x.roundAt(x.e+frac, mode) }

// intFrac returns the integer and fraction digit strings (no padding).
func (x dec) intFrac() (string, string) {
	if len(x.d) == 0 {
		return "0", ""
	}
	if x.e <= 0 {
		return "0", strings.Repeat("0", -x.e) + string(x.d)
	}
	if x.e >= len(x.d) {
		return string(x.d) + strings.Repeat("0", x.e-len(x.d)), ""
	}
	return string(x.d[:x.e]), string(x.d[x.e:])
}
