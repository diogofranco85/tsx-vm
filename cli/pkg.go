package main

import (
	"errors"
	"fmt"
	"strings"

	"github.com/diogofranco85/tsx-vm/compiler"
)

// The package commands work on the project in the current directory (or the
// nearest tsv.package.json above it).

func cmdGet(args []string) error {
	const use = "usage: tsv get <module>[@<version>]   e.g. tsv get github.com/user/repo@v1.2.3"
	if len(args) != 1 || strings.HasPrefix(args[0], "-") {
		return errors.New(use)
	}
	mod, ver, _ := strings.Cut(args[0], "@")
	got, err := compiler.Get(".", mod, ver)
	if err != nil {
		return err
	}
	fmt.Println("added", got)
	return nil
}

func cmdTidy(args []string) error {
	if len(args) != 0 {
		return errors.New("usage: tsv tidy")
	}
	added, removed, err := compiler.Tidy(".")
	if err != nil {
		return err
	}
	for _, a := range added {
		fmt.Println("added", a)
	}
	for _, r := range removed {
		fmt.Println("removed", r)
	}
	return nil
}

func cmdVendor(args []string) error {
	if len(args) != 0 {
		return errors.New("usage: tsv vendor")
	}
	mods, err := compiler.Vendor(".")
	if err != nil {
		return err
	}
	for _, m := range mods {
		fmt.Println("vendored", m)
	}
	return nil
}

func cmdMod(args []string) error {
	const use = "usage: tsv mod why <module> | tsv mod graph"
	switch {
	case len(args) == 2 && args[0] == "why":
		chain, err := compiler.Why(".", args[1])
		if err != nil {
			return err
		}
		fmt.Println(strings.Join(chain, "\n"))
		return nil
	case len(args) == 1 && args[0] == "graph":
		lines, err := compiler.Graph(".")
		if err != nil {
			return err
		}
		for _, l := range lines {
			fmt.Println(l)
		}
		return nil
	}
	return errors.New(use)
}
