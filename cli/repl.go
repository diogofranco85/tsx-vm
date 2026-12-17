package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/diogofranco85/tsx-vm/lsp"
	"github.com/diogofranco85/tsx-vm/repl"
	"github.com/diogofranco85/tsx-vm/vm"
)

// cmdRepl starts the interactive session (spec/repl.md). It takes the
// permission flags of `run`; the session's directory is the current one.
func cmdRepl(args []string) error {
	const use = "usage: tsv repl [--allow-...] [--permission-profile=<name>]"
	var pf permFlags
	for _, a := range args {
		ok, err := pf.take(a)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("unknown argument %q\n%s", a, use)
		}
	}
	rp, err := resolvePerms(".", &pf, "")
	if err != nil {
		return err
	}
	host := &vm.Host{Args: []string{"repl"}}
	rp.host(host)
	if files, err := manifestEnvFiles("./x"); err != nil {
		return err
	} else if len(files) > 0 {
		defaults, err := vm.EnvFileDefaults(files)
		if err != nil {
			return fmt.Errorf("--env-file: %w", err)
		}
		host.EnvDefaults = defaults
	}
	cfg := repl.Config{Dir: ".", Host: host, Build: rp.buildDev(), Prompt: isTerminal(os.Stdin)}
	if cfg.Prompt {
		fmt.Println("tsv repl: .help for help, .exit to leave")
	}
	err = repl.Run(cfg, os.Stdin, os.Stdout, os.Stderr)
	var exit *repl.ExitError
	if errors.As(err, &exit) {
		os.Exit(exit.Code)
	}
	return err
}

// isTerminal reports a character device, which is what a terminal is; the
// prompt is only shown there, so piped input prints nothing extra.
func isTerminal(f *os.File) bool {
	st, err := f.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}

// cmdLSP serves the Language Server Protocol on stdio (spec/lsp.md). Nothing
// but protocol messages may reach stdout.
func cmdLSP(args []string) error {
	if len(args) > 0 {
		return errors.New("usage: tsv lsp (the server speaks LSP on stdin and stdout)")
	}
	if code := lsp.New(os.Stdin, os.Stdout, os.Stderr).Serve(); code != 0 {
		os.Exit(code)
	}
	return nil
}
