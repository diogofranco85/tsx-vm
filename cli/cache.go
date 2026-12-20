package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/diogofranco85/tsx-vm/compiler"
)

// openCache is the build cache of the program whose entry is file, or nil
// when it is off: --no-cache, a bytecode image, or a location that never
// gets one (the filesystem root, the shared temp directory). An existing
// cache folder that is not safe to use is reported once and skipped.
func openCache(file string, off bool) *compiler.BuildCache {
	if off {
		return nil
	}
	c, err := compiler.OpenBuildCache(file)
	if err != nil {
		if !errors.Is(err, compiler.ErrCacheUnsupported) {
			fmt.Fprintf(os.Stderr, "warning: build cache off: %v\n", err)
		}
		return nil
	}
	return c
}

// cmdCache is `tsv cache dir|clean [file|dir]`: the cache of the project that
// holds the argument (default: the current directory).
func cmdCache(args []string) error {
	const use = "usage: tsv cache dir|clean [file.tsv|dir]"
	if len(args) == 0 || len(args) > 2 {
		return errors.New(use)
	}
	where := "."
	if len(args) == 2 {
		where = args[1]
	}
	if st, err := os.Stat(where); err == nil && st.IsDir() {
		where += "/x.tsv" // only its directory matters
	}
	dir, err := compiler.BuildCacheDir(where)
	if err != nil {
		return err
	}
	switch args[0] {
	case "dir":
		fmt.Println(dir)
	case "clean":
		n, size, err := (&compiler.BuildCache{Dir: dir}).Clean()
		if err != nil {
			return err
		}
		fmt.Printf("removed %d entries (%d bytes) from %s\n", n, size, dir)
	default:
		return errors.New(use)
	}
	return nil
}
