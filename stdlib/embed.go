// Package stdlib holds the parts of the standard library written in TSX-VM
// itself, embedded so the compiler needs no files at run time.
package stdlib

import (
	"embed"
)

// ErrorPrelude is error.tsv: the Error class hierarchy.
//
//go:embed error.tsv
var ErrorPrelude string

// ArrayLib is array.tsv: the callback methods of Array<T>, as generic
// functions instantiated per type by the compiler.
//
//go:embed array.tsv
var ArrayLib string

// PromiseLib is promise.tsv: the Promise and timer prelude, and the generic
// functions behind Promise methods, statics and timers.
//
//go:embed promise.tsv
var PromiseLib string

// Standard modules written in TSX-VM, by file name without extension. The
// compiler links one into a program when it imports it (`fs`, `path`...) or
// mentions a global it declares (`Map`, `JSON`...).
//
//go:embed modules/*.tsv
var modules embed.FS

// Module returns the source of the standard module called name.
func Module(name string) (string, bool) {
	b, err := modules.ReadFile("modules/" + name + ".tsv")
	return string(b), err == nil
}
