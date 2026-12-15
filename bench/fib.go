//go:build ignore

// Go twin of fib.tsv for `make bench`; run with `go run bench/fib.go`.
package main

import "fmt"

func fib(n float64) float64 {
	if n < 2 {
		return n
	}
	return fib(n-1) + fib(n-2)
}

func main() { fmt.Println(fib(30)) }
