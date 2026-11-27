//go:build ignore

// Go twin of async.tsv for `make bench`; run with `go run bench/async.go`.
package main

import "fmt"

func step(n float64) float64 { return n + 1 }

// run calls step directly: Go has no await, so this measures only the loop.
func run() float64 {
	n := 0.0
	for i := 0; i < 50000; i++ {
		n = step(n)
	}
	return n
}

func main() { fmt.Println(run() + run()) }
