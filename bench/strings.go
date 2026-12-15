//go:build ignore

// Go twin of strings.tsv for `make bench`; run with `go run bench/strings.go`.
package main

import (
	"fmt"
	"strconv"
	"strings"
)

func main() {
	total := 0
	for i := 0; i < 20000; i++ {
		s := fmt.Sprintf("key-%d-%d", i, i*2)
		parts := strings.Split(s, "-")
		total += len(s) + len(parts[2]) + strings.Index(s, strconv.Itoa(i))
		if strings.HasPrefix(parts[2], "1") {
			total++
		}
	}
	fmt.Println(total)
}
