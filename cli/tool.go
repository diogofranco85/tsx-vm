package main

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/diogofranco85/tsx-vm/compiler"
	"github.com/diogofranco85/tsx-vm/vm"
)

// Tools (stage 59b): `tsv add --global` of a "type": "tool" package installs a
// command in ~/.tsv/bin; the command is a symlink to this binary, which sees
// its own name in argv[0] (see main) and runs the image with exactly the
// permissions the user approved at install time.

// runTool runs the installed tool cmd with args. Nothing on the command line or
// in the environment can widen what the record granted.
func runTool(cmd string, args []string) error {
	rec, image, err := compiler.LoadTool(cmd)
	if err != nil {
		return err
	}
	p, err := vm.Unmarshal(image)
	if err == nil {
		err = vm.Verify(p)
	}
	if err != nil {
		return fmt.Errorf("tool %q: %w", cmd, err)
	}
	beforeVM()
	err = vm.RunWith(p, os.Stdout, os.Stderr, vm.Options{Host: &vm.Host{Perms: rec.Perms, Args: append([]string{cmd}, args...)}})
	var exit *vm.ExitError
	if errors.As(err, &exit) {
		os.Exit(exit.Code)
	}
	return err
}

// installTool shows what the tool asks for, gets it approved (a prompt on a
// terminal, --yes otherwise) and installs it. An update that asks for nothing
// new installs without asking again.
func installTool(plan *compiler.ToolPlan, yes bool) error {
	old, had, err := plan.Previous()
	if err != nil {
		return err
	}
	var cmds []string
	for _, b := range plan.Bins {
		cmds = append(cmds, b.Cmd)
	}
	fmt.Fprintf(os.Stderr, "tool %s@%s installs: %s\n", plan.Module, plan.Version, strings.Join(cmds, ", "))
	if !had || compiler.PermsGrow(old, plan.Perms) {
		if had {
			fmt.Fprintln(os.Stderr, "this version asks for more permissions than you approved before:")
		} else {
			fmt.Fprintln(os.Stderr, "it runs with these permissions (from its tsv.package.json), and no others:")
		}
		for _, l := range compiler.DescribePerms(plan.Perms) {
			fmt.Fprintln(os.Stderr, "  "+l)
		}
		if err := approve(yes); err != nil {
			return err
		}
	}
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	if err != nil {
		return err
	}
	done, err := plan.Install(exe)
	for _, c := range done {
		fmt.Println("installed", filepath.Join(compiler.ToolBinDir(), c))
	}
	if err != nil {
		return err
	}
	pathHint()
	return nil
}

func approve(yes bool) error {
	if yes {
		return nil
	}
	if !stdinIsTerminal() {
		return errors.New("the tool needs your approval of the permissions above, and there is no terminal to ask on; review them and run again with --yes")
	}
	fmt.Fprint(os.Stderr, "Approve these permissions? [y/N] ")
	line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	if a := strings.ToLower(strings.TrimSpace(line)); a != "y" && a != "yes" {
		return errors.New("not approved; nothing installed")
	}
	return nil
}

// pathHint says once to add ~/.tsv/bin to PATH when it is not there.
func pathHint() {
	bin := compiler.ToolBinDir()
	for _, d := range filepath.SplitList(os.Getenv("PATH")) {
		if filepath.Clean(d) == bin {
			return
		}
	}
	marker := filepath.Join(filepath.Dir(bin), "tools", ".path-hint")
	if _, err := os.Stat(marker); err == nil {
		return
	}
	os.WriteFile(marker, nil, 0o600)
	fmt.Fprintf(os.Stderr, "add %s to your PATH to run installed tools, e.g.: export PATH=\"%s:$PATH\"\n", bin, bin)
}

// removeTools is `tsv remove --global`.
func removeTools(names []string) error {
	for _, n := range names {
		gone, err := compiler.RemoveTool(n)
		if err != nil {
			return err
		}
		for _, c := range gone {
			fmt.Println("removed", c)
		}
	}
	return nil
}

// updateTools is `tsv update --global [tool ...]`.
func updateTools(names []string, yes bool) error {
	seen := map[string]bool{}
	for _, r := range compiler.InstalledTools() {
		if len(names) > 0 && !contains(names, r.Cmd) && !contains(names, r.Module) {
			continue
		}
		if seen[r.Module] {
			continue
		}
		seen[r.Module] = true
		plan, err := compiler.PrepareTool(r.Module, "")
		if err != nil {
			return err
		}
		if plan == nil {
			return fmt.Errorf("%s is no longer a tool", r.Module)
		}
		if plan.Version == r.Version && plan.Version != "local" {
			fmt.Printf("%s@%s is up to date\n", r.Module, r.Version)
			continue
		}
		if err := installTool(plan, yes); err != nil {
			return err
		}
	}
	return nil
}

// stdinIsTerminal is a character device that is not /dev/null.
func stdinIsTerminal() bool {
	st, err := os.Stdin.Stat()
	if err != nil || st.Mode()&os.ModeCharDevice == 0 {
		return false
	}
	null, err := os.Stat(os.DevNull)
	return err != nil || !os.SameFile(st, null)
}
