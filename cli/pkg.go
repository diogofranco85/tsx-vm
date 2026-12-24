package main

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/diogofranco85/tsx-vm/compiler"
)

// quietArgs removes --quiet/-q from args; unless it was there, progress of the
// downloads goes to stderr and the returned func prints the summary.
func quietArgs(args []string) ([]string, func()) {
	var rest []string
	quiet := false
	for _, a := range args {
		if a == "--quiet" || a == "-q" {
			quiet = true
		} else {
			rest = append(rest, a)
		}
	}
	if quiet {
		compiler.SetProgress(nil)
		return rest, func() {}
	}
	p := compiler.NewProgress(os.Stderr, os.Stderr)
	compiler.SetProgress(p)
	return rest, p.Summary
}

// The package commands work on the project in the current directory (or the
// nearest tsv.package.json above it).

func cmdAdd(args []string) error {
	args, summary := quietArgs(args)
	defer summary()
	if len(args) == 0 {
		return cmdInstall(nil)
	}
	sec := compiler.SecDeps
	var mods []string
	var opt compiler.AddOptions
	yes := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--global" || a == "-g":
			opt.Global = true
			continue
		case a == "--yes" || a == "-y":
			yes = true
			continue
		case a == "--no-name":
			opt.NoName = true
			continue
		case a == "--name" && i+1 < len(args):
			i++
			opt.Name = args[i]
			continue
		case strings.HasPrefix(a, "--name="):
			opt.Name = strings.TrimPrefix(a, "--name=")
			continue
		}
		switch a {
		case "-D", "--save-dev", "--dev":
			sec = compiler.SecDev
		case "--peer", "--save-peer":
			sec = compiler.SecPeer
		default:
			if strings.HasPrefix(a, "-") {
				return errors.New("usage: tsv add [-D|--save-dev|--dev | --peer|--save-peer] [--global] [--name <n> | --no-name] [--yes] <module>[@<version>] ...   e.g. tsv add github.com/user/repo@v1.2.3; with --peer the version is an npm range (tsv add --peer github.com/user/repo@\">=1 <3\")")
			}
			mods = append(mods, a)
		}
	}
	if len(mods) == 0 {
		return errors.New("tsv add: no module given")
	}
	if opt.Name != "" && len(mods) != 1 {
		return errors.New("tsv add: --name takes exactly one module")
	}
	for _, a := range mods {
		mod, ver, _ := strings.Cut(a, "@")
		if strings.HasPrefix(a, "git@") { // git@host:owner/repo.git[@version]
			mod, ver = a, ""
			if i := strings.LastIndex(a, "@"); i > len("git@") {
				mod, ver = a[:i], a[i+1:]
			}
		}
		if opt.Global && sec == compiler.SecDeps {
			plan, err := compiler.PrepareTool(mod, ver)
			if err != nil {
				return err
			}
			if plan != nil { // a tool: a command in ~/.tsv/bin, the current project is untouched
				if err := installTool(plan, yes); err != nil {
					return err
				}
				continue
			}
		}
		got, note, err := compiler.AddWith(".", mod, ver, sec, opt)
		if err != nil {
			return err
		}
		if note != "" {
			fmt.Println("note:", note)
		}
		fmt.Println("added", got)
	}
	return nil
}

// cmdInstall is `tsv install`: with modules it is `tsv add`, without it
// downloads what the manifest lists.
func cmdInstall(args []string) error {
	args, summary := quietArgs(args)
	defer summary()
	frozen, production, global, yes := false, false, false, false
	var mods []string
	for _, a := range args {
		switch a {
		case "--global", "-g":
			global = true
		case "--yes", "-y":
			yes = true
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
			return errors.New("usage: tsv install [--frozen] [--global] [--production|--omit=dev]   (the flags take no modules; use tsv add)")
		}
		if global {
			mods = append([]string{"--global"}, mods...)
		}
		if yes {
			mods = append([]string{"--yes"}, mods...)
		}
		return cmdAdd(mods)
	}
	if global && frozen {
		return errors.New("usage: tsv install [--global] [--production|--omit=dev]   (--frozen changes nothing, so --global has no effect)")
	}
	got, err := compiler.InstallWith(".", frozen, production, global)
	if err != nil {
		return err
	}
	for _, m := range got {
		fmt.Println("installed", m)
	}
	return nil
}

func cmdRemove(args []string) error {
	if len(args) > 1 && (args[0] == "--global" || args[0] == "-g") {
		return removeTools(args[1:])
	}
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return errors.New("usage: tsv remove <module> ...   |   tsv remove --global <command|module> ...")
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
	args, summary := quietArgs(args)
	defer summary()
	if len(args) > 0 && (args[0] == "--global" || args[0] == "-g") {
		yes := false
		var names []string
		for _, a := range args[1:] {
			if a == "--yes" || a == "-y" {
				yes = true
			} else {
				names = append(names, a)
			}
		}
		return updateTools(names, yes)
	}
	if len(args) > 0 && strings.HasPrefix(args[0], "-") {
		return errors.New("usage: tsv update [<module> ...]   |   tsv update --global [--yes] [<command|module> ...]")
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
