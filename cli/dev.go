package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/diogofranco85/tsx-vm/dev"
	"github.com/diogofranco85/tsx-vm/vm"
)

// cmdDev runs a program and keeps it running while its sources change
// (spec/hotreload.md). It takes the permission and --env-file flags of run.
func cmdDev(args []string) error {
	const use = "usage: tsv dev [--allow-...] [--env-file=<file>] <file.tsv> [args...]"
	cfg := dev.Config{Stdout: os.Stdout, Stderr: os.Stderr, Status: os.Stderr}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if cfg.Entry != "" {
			cfg.Args = append(cfg.Args, a)
			continue
		}
		if class, scopes, ok := vm.ParsePermissionFlag(a); ok {
			if class == "net" {
				if err := vm.ValidateNetScopes(scopes); err != nil {
					return err
				}
			}
			cfg.Perms.Grant(class, scopes)
			continue
		}
		if path, ok := strings.CutPrefix(a, "--env-file="); ok && path != "" {
			cfg.EnvFiles = append(cfg.EnvFiles, path)
			continue
		}
		switch {
		case a == "--allow-all":
			cfg.Perms = vm.AllowAll()
		case strings.HasPrefix(a, "-"):
			return fmt.Errorf("unknown flag %q for tsv dev\n%s", a, use)
		default:
			cfg.Entry = a
		}
	}
	if cfg.Entry == "" || strings.HasSuffix(cfg.Entry, ".tsvc") {
		return errors.New(use)
	}
	if len(cfg.EnvFiles) == 0 {
		files, err := manifestEnvFiles(cfg.Entry)
		if err != nil {
			return err
		}
		cfg.EnvFiles = files
	}
	// Ctrl-C and SIGTERM go to the program's own handlers first (Session.Stop);
	// the first one ends the session, which waits for them.
	// The program gets the signal that arrived: SIGINT stays SIGINT.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := dev.New(cfg)
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigs)
	go func() {
		if sig, ok := <-sigs; ok {
			s.SetSignal(map[os.Signal]string{os.Interrupt: "SIGINT", syscall.SIGTERM: "SIGTERM"}[sig])
			cancel()
		}
	}()
	return s.Run(ctx)
}
