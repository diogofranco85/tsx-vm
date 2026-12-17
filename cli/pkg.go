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
	sec := compiler.SecDeps
	var mods []string
	for _, a := range args {
		switch a {
		case "-D", "--save-dev", "--dev":
			sec = compiler.SecDev
		case "--peer", "--save-peer":
			sec = compiler.SecPeer
		default:
			if strings.HasPrefix(a, "-") {
				return errors.New("usage: tsv add [-D|--save-dev|--dev | --peer|--save-peer] <module>[@<version>] ...   e.g. tsv add github.com/user/repo@v1.2.3; with --peer the version is an npm range (tsv add --peer github.com/user/repo@\">=1 <3\")")
			}
			mods = append(mods, a)
		}
	}
	if len(mods) == 0 {
		return errors.New("tsv add: no module given")
	}
	for _, a := range mods {
		mod, ver, _ := strings.Cut(a, "@")
		got, err := compiler.AddTo(".", mod, ver, sec)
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
	frozen, production := false, false
	var mods []string
	for _, a := range args {
		switch a {
		case "--frozen":
			frozen = true
		case "--production", "--omit=dev":
			production = true
		default:
			mods = append(mods, a)
		}
	}
	if len(mods) > 0 {
		if frozen || production {
			return errors.New("usage: tsv install [--frozen] [--production|--omit=dev]   (the flags take no modules; use tsv add)")
		}
		return cmdAdd(mods)
	}
	got, err := compiler.Install(".", frozen, production)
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
	production := len(args) == 1 && (args[0] == "--production" || args[0] == "--omit=dev")
	if len(args) != 0 && !production {
		return errors.New("usage: tsv vendor [--production|--omit=dev]")
	}
	mods, err := compiler.Vendor(".", production)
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
