package main

import (
	"errors"
	"fmt"
	"strings"

	"github.com/diogofranco85/tsx-vm/compiler"
)

// The package commands work on the project in the current directory (or the
// nearest tsv.package.json above it).

func cmdAdd(args []string) error {
	if len(args) == 0 {
		return cmdInstall(nil)
	}
	for _, a := range args {
		if strings.HasPrefix(a, "-") {
			return errors.New("usage: tsv add <module>[@<version>] ...   e.g. tsv add github.com/user/repo@v1.2.3")
		}
	}
	for _, a := range args {
		mod, ver, _ := strings.Cut(a, "@")
		got, err := compiler.Add(".", mod, ver)
		if err != nil {
			return err
		}
		fmt.Println("added", got)
	}
	return nil
}

// cmdInstall is `tsv install`: with modules it is `tsv add`, without it
// downloads what the manifest lists.
func cmdInstall(args []string) error {
	frozen := false
	var mods []string
	for _, a := range args {
		if a == "--frozen" {
			frozen = true
		} else {
			mods = append(mods, a)
		}
	}
	if len(mods) > 0 {
		if frozen {
			return errors.New("usage: tsv install [--frozen]   (--frozen takes no modules; use tsv add)")
		}
		return cmdAdd(mods)
	}
	got, err := compiler.Install(".", frozen)
	if err != nil {
		return err
	}
	for _, m := range got {
		fmt.Println("installed", m)
	}
	return nil
}

func cmdRemove(args []string) error {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return errors.New("usage: tsv remove <module> ...")
	}
	if err := compiler.Remove(".", args); err != nil {
		return err
	}
	for _, m := range args {
		fmt.Println("removed", m)
	}
	return nil
}

func cmdUpdate(args []string) error {
	if len(args) > 0 && strings.HasPrefix(args[0], "-") {
		return errors.New("usage: tsv update [<module> ...]")
	}
	got, err := compiler.UpdateDeps(".", args)
	if err != nil {
		return err
	}
	for _, l := range got {
		fmt.Println("updated", l)
	}
	return nil
}

func cmdPrune(args []string) error {
	if len(args) != 0 {
		return errors.New("usage: tsv prune")
	}
	added, removed, err := compiler.Prune(".")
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

func cmdWhy(args []string) error {
	if len(args) != 1 {
		return errors.New("usage: tsv why <module>")
	}
	chain, err := compiler.Why(".", args[0])
	if err != nil {
		return err
	}
	fmt.Println(strings.Join(chain, "\n"))
	return nil
}

func cmdList(args []string) error {
	if len(args) != 0 {
		return errors.New("usage: tsv list")
	}
	lines, err := compiler.Graph(".")
	if err != nil {
		return err
	}
	for _, l := range lines {
		fmt.Println(l)
	}
	return nil
}

// renamed maps the old Go-style commands to the ones that replaced them.
var renamed = map[string]string{"get": "tsv add", "tidy": "tsv prune", "mod": "tsv why or tsv list"}
