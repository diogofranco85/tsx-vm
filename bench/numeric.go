//go:build ignore

// Go twin of numeric.tsv for `make bench`; run with `go run bench/numeric.go`.
package main

import "fmt"

func main() {
	var xs []float64
	for i := 0; i < 2000000; i++ {
		xs = append(xs, float64(i)*0.5)
	}
	acc := 0.0
	for r := 0; r < 5; r++ {
		for i := 0; i < len(xs); i++ {
			acc += xs[i]
		}
	}
	fmt.Println(int64(acc))
}
