// Command tsv builds, runs and disassembles TSX-VM programs.
package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/diogofranco85/tsx-vm/compiler"
	"github.com/diogofranco85/tsx-vm/vm"
)

const usage = `tsv - the TSX-VM toolchain

usage:
  tsv run [--gc-stats] [--max-memory <bytes>] <file.tsv|file.tsvc>
                                   compile if needed, then execute
  tsv build <file.tsv> [-o out]    compile to bytecode (.tsvc)
  tsv disasm <file.tsv|file.tsvc>  print readable bytecode
  tsv fmt [--check] [path...]      format .tsv files in place (- reads stdin)

Source files use the .tsv extension; bytecode uses .tsvc.`

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		fmt.Println(usage)
		return nil
	}

	switch args[0] {
	case "run":
		return cmdRun(args[1:])
	case "build":
		return cmdBuild(args[1:])
	case "disasm":
		return cmdDisasm(args[1:])
	case "fmt":
		return cmdFmt(args[1:])
	case "-h", "--help", "help":
		fmt.Println(usage)
		return nil
	default:
		return fmt.Errorf("unknown command %q\n\n%s", args[0], usage)
	}
}

// load produces a program from either a source file or a bytecode image,
// deciding by extension so `tsv run` works on both.
func load(path string) (*vm.Program, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	if strings.HasSuffix(path, ".tsvc") {
		p, err := vm.Unmarshal(data)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		return p, nil
	}
	// Diagnostics use the base name so they stay short and stable in tests.
	return compiler.Build(string(data), filepath.Base(path))
}

func cmdRun(args []string) error {
	const use = "usage: tsv run [--gc-stats] [--max-memory <bytes>] <file.tsv|file.tsvc>"
	var opts vm.Options
	var file string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--gc-stats":
			opts.Stats = func(s vm.GCStats) { fmt.Fprintln(os.Stderr, s) }
		case "--max-memory":
			if i+1 >= len(args) {
				return fmt.Errorf("--max-memory needs a number of bytes")
			}
			n, err := strconv.Atoi(args[i+1])
			if err != nil || n <= 0 {
				return fmt.Errorf("--max-memory needs a positive number of bytes, got %q", args[i+1])
			}
			opts.MemoryLimit = n
			i++
		default:
			if file != "" {
				return errors.New(use)
			}
			file = args[i]
		}
	}
	if file == "" {
		return fmt.Errorf(use)
	}
	p, err := load(file)
	if err != nil {
		return err
	}
	return vm.RunWith(p, os.Stdout, os.Stderr, opts)
}

func cmdBuild(args []string) error {
	var src, out string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-o":
			if i+1 >= len(args) {
				return fmt.Errorf("-o needs a file name")
			}
			out = args[i+1]
			i++
		default:
			if src != "" {
				return fmt.Errorf("usage: tsv build <file.tsv> [-o out.tsvc]")
			}
			src = args[i]
		}
	}
	if src == "" {
		return fmt.Errorf("usage: tsv build <file.tsv> [-o out.tsvc]")
	}
	if out == "" {
		out = strings.TrimSuffix(src, ".tsv") + ".tsvc"
	}

	p, err := load(src)
	if err != nil {
		return err
	}
	image, err := p.Marshal()
	if err != nil {
		return err
	}
	if err := os.WriteFile(out, image, 0o644); err != nil {
		return err
	}
	fmt.Printf("wrote %s (%d bytes)\n", out, len(image))
	return nil
}

func cmdDisasm(args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: tsv disasm <file.tsv|file.tsvc>")
	}
	p, err := load(args[0])
	if err != nil {
		return err
	}
	fmt.Print(p.Disassemble())
	return nil
}
