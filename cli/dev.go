package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/diogofranco85/tsx-vm/compiler"
	"github.com/diogofranco85/tsx-vm/dev"
	"github.com/diogofranco85/tsx-vm/vm"
)

// cmdDev runs a program and keeps it running while its sources change
// (spec/hotreload.md). It takes the permission and --env-file flags of run.
func cmdDev(args []string) error {
	const use = "usage: tsv dev [--allow-...] [--env-file=<file>] <file.tsv> [args...]"
	var pf permFlags
	cfg := dev.Config{Stdout: os.Stdout, Stderr: os.Stderr, Status: os.Stderr}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if cfg.Entry != "" {
			cfg.Args = append(cfg.Args, a)
			continue
		}
		if a == "--" {
			f, err := entrypointFile("dev")
			if err != nil {
				return err
			}
			cfg.Entry, cfg.Args = f, append(cfg.Args, args[i+1:]...)
			break
		}
		if ok, err := pf.take(a); err != nil {
			return err
		} else if ok {
			continue
		}
		if path, ok := strings.CutPrefix(a, "--env-file="); ok && path != "" {
			cfg.EnvFiles = append(cfg.EnvFiles, path)
			continue
		}
		switch {
		case strings.HasPrefix(a, "-"):
			return fmt.Errorf("unknown flag %q for tsv dev\n%s", a, use)
		default:
			cfg.Entry = a
		}
	}
	if cfg.Entry == "" {
		f, err := entrypointFile("dev")
		if err != nil {
			return fmt.Errorf("%w\n%s", err, use)
		}
		cfg.Entry = f
	}
	if strings.HasSuffix(cfg.Entry, ".tsvc") {
		return errors.New(use)
	}
	if err := refuseProgramEntry(cfg.Entry); err != nil {
		return err
	}
	dir := filepath.Dir(cfg.Entry)
	// A program that rewrites its manifest must not widen its own grants:
	// when a recomputation grows them, the run keeps the ones it started with.
	var applied *resolved
	cfg.Resolve = func() (vm.Permissions, string, compiler.BuildOptions, error) {
		rp, err := resolvePerms(dir, &pf, "dev")
		if err != nil {
			return vm.Permissions{}, "", compiler.BuildOptions{}, err
		}
		if err := rp.manifest.RequireProgram("tsv dev"); err != nil {
			return vm.Permissions{}, "", compiler.BuildOptions{}, err
		}
		if applied != nil && grows(applied, rp) {
			fmt.Fprintln(os.Stderr, "tsv dev: the permissions in tsv.package.json grew; keeping the previous ones. Restart `tsv dev` to apply them.")
			rp = applied
		}
		applied = rp
		man := ""
		if rp.manifest != nil {
			man = rp.manifest.Path()
		}
		return rp.perms, man, rp.buildDev(), nil
	}
	if _, _, _, err := cfg.Resolve(); err != nil {
		return err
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
