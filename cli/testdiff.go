package main

import "strings"

// lineDiff renders what a failed toEqual expected and received as a line
// diff: a line only in expected starts with "- ", one only in received with
// "+ ", a shared one with two spaces. Colors (red and green) only when asked.
func lineDiff(expected, received string, color bool) string {
	a, b := strings.Split(expected, "\n"), strings.Split(received, "\n")
	// lcs[i][j] is the length of the longest common subsequence of a[i:], b[j:].
	lcs := make([][]int, len(a)+1)
	for i := range lcs {
		lcs[i] = make([]int, len(b)+1)
	}
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(b) - 1; j >= 0; j-- {
			if a[i] == b[j] {
				lcs[i][j] = lcs[i+1][j+1] + 1
			} else {
				lcs[i][j] = max(lcs[i+1][j], lcs[i][j+1])
			}
		}
	}
	paint := func(code, line string) string {
		if color {
			return "\x1b[" + code + "m" + line + "\x1b[0m"
		}
		return line
	}
	var out []string
	i, j := 0, 0
	for i < len(a) || j < len(b) {
		switch {
		case i < len(a) && j < len(b) && a[i] == b[j]:
			out = append(out, "  "+a[i])
			i++
			j++
		case i < len(a) && (j == len(b) || lcs[i+1][j] >= lcs[i][j+1]):
			out = append(out, paint("32", "- "+a[i]))
			i++
		default:
			out = append(out, paint("31", "+ "+b[j]))
			j++
		}
	}
	return strings.Join(out, "\n")
}
