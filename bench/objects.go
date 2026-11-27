//go:build ignore

// Go twin of objects.tsv for `make bench`; run with `go run bench/objects.go`.
package main

import "fmt"

type Point struct{ x, y float64 }

func newPoint(x, y float64) *Point { return &Point{x, y} }

func (p *Point) add(o *Point) *Point { return newPoint(p.x+o.x, p.y+o.y) }

func main() {
	var points []*Point
	for i := 0; i < 100000; i++ {
		points = append(points, newPoint(float64(i), float64(i+1)))
	}
	sum := newPoint(0, 0)
	for _, p := range points {
		sum = sum.add(p)
	}
	m := map[float64]float64{}
	for i := 0; i < 100000; i++ {
		m[float64(i%1000)] = float64(i)
	}
	fmt.Println(int64(sum.x), int64(sum.y), len(m))
}
