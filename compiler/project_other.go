//go:build !unix

package compiler

import "os"

// ownedByMe: there is no ownership check outside Unix.
func ownedByMe(os.FileInfo) bool { return true }
