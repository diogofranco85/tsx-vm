//go:build !unix

package vm

import "os"

const staticOpenFlags = os.O_RDONLY
