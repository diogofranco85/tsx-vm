// Package stdlib holds the parts of the standard library written in TSX-VM
// itself, embedded so the compiler needs no files at run time.
package stdlib

import _ "embed"

// ErrorPrelude is error.tsv: the Error class hierarchy.
//
//go:embed error.tsv
var ErrorPrelude string
