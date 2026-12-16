#!/usr/bin/env bash
#
# tsv.sh - one entry point for the TSX-VM toolchain.
#
#   ./tsv.sh                      check, test and run every example
#   ./tsv.sh build-toolchain      compile the compiler + VM into bin/tsv
#   ./tsv.sh test                 gofmt + go vet + go test
#   ./tsv.sh run <file.tsv>       compile and execute a program
#   ./tsv.sh build <file.tsv>     write <file>.tsvc
#   ./tsv.sh disasm <file.tsv>    print readable bytecode
#   ./tsv.sh examples             run every example in examples/
#   ./tsv.sh demo <file.tsv>      disassemble, build, then run via bytecode
#   ./tsv.sh clean                remove bin/ and generated .tsvc files
#
set -euo pipefail

cd "$(dirname "$0")"

# Never try to download a toolchain: go.mod asks for 1.26, and whatever Go is
# installed should be used as is, offline.
export GOTOOLCHAIN=local

BIN=bin/tsv

# Locate a Go toolchain: PATH first, then the usual install locations.
find_go() {
  for candidate in \
    "$(command -v go 2>/dev/null || true)" \
    "$HOME/.local/share/go/bin/go" \
    /usr/local/go/bin/go \
    "$HOME/go/bin/go"
  do
    [ -n "$candidate" ] && [ -x "$candidate" ] || continue
    if "$candidate" version >/dev/null 2>&1; then
      echo "$candidate"
      return
    fi
  done
  echo "error: no working Go toolchain found (need Go 1.26 or newer)." >&2
  echo "Install Go, or place it at ~/.local/share/go, then re-run." >&2
  exit 1
}

GO="$(find_go)"
GOFMT="$(dirname "$GO")/gofmt"

hr() { printf '\n\033[1m== %s\033[0m\n' "$1"; }

# build_toolchain compiles the compiler and the VM into a single binary. Both
# live in one executable because the CLI needs both: `build` uses the compiler,
# `run` uses the VM, and `run file.tsv` uses both.
cmd_build_toolchain() {
  hr "building the toolchain"
  mkdir -p "$(dirname "$BIN")"
  local ver date
  ver="$(cat VERSION)"
  date="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
  "$GO" build -trimpath -ldflags="-s -w -X main.version=$ver -X main.buildDate=$date" -o "$BIN" ./cli
  printf 'compiler + VM -> %s (%s)\n' "$BIN" "$(du -h "$BIN" | cut -f1)"
  "$BIN" --version
}

# tsv runs the CLI. It uses bin/tsv when it is already built and newer than the
# sources, and falls back to `go run` otherwise, so no command needs an
# explicit build step first.
tsv() {
  if [ -x "$BIN" ] && [ -z "$(find compiler vm cli stdlib go.mod -newer "$BIN" 2>/dev/null)" ]; then
    "$BIN" "$@"
  else
    "$GO" run ./cli "$@"
  fi
}

cmd_test() {
  hr "go version"
  "$GO" version

  hr "gofmt"
  if [ -x "$GOFMT" ]; then
    unformatted="$("$GOFMT" -l compiler vm cli stdlib)"
    if [ -n "$unformatted" ]; then
      echo "needs gofmt:" >&2
      echo "$unformatted" >&2
      return 1
    fi
    echo "clean"
  else
    echo "gofmt not found next to $GO, skipping"
  fi

  hr "go vet"
  "$GO" vet ./...
  echo "clean"

  hr "go test"
  "$GO" test ./... -count=1
}

cmd_examples() {
  for f in examples/*.tsv; do
    [ "$f" = examples/error.tsv ] && continue # deliberately invalid sample
    hr "run $f"
    if [ "$f" = examples/jobs.tsv ]; then
      tsv run --virtual-clock "$f" # its output is the order of its timers
    elif [ "$f" = examples/http.tsv ]; then
      tsv run --allow-net=127.0.0.1 "$f" # its server listens on the loopback
    elif [ "$f" = examples/os.tsv ]; then
      tsv run --allow-sys "$f" # reads the machine's facts
    elif [ "$f" = examples/child_process.tsv ]; then
      tsv run --allow-run "$f" # starts echo, cat and sh
    elif [ "$f" = examples/cluster.tsv ]; then
      tsv run --allow-net=127.0.0.1 "$f" # workers share a loopback port
    elif [ "$f" = examples/http_app.tsv ]; then
      tsv run --allow-net=127.0.0.1 --allow-read=examples/http_app_assets "$f" # router + static mount
    else
      tsv run "$f"
    fi
  done
  # A directory with a main.tsv is a multi-file program; main.tsv is its entry.
  for f in examples/*/main.tsv; do
    [ -f "$f" ] || continue
    hr "run $f"
    if [ "$f" = examples/modules/main.tsv ]; then
      # Reads TSV_ENV from its .env, the way cli/modules_test.go runs it.
      tsv run --allow-env=TSV_ENV --env-file=examples/modules/.env "$f"
    else
      tsv run "$f"
    fi
  done
}

# demo shows the whole pipeline on one file: source -> bytecode -> execution,
# running the compiled image rather than the source so the loader is exercised.
cmd_demo() {
  local src="$1"
  local out="${src%.tsv}.tsvc"

  hr "disassemble $src"
  tsv disasm "$src"

  hr "build $src"
  tsv build "$src" -o "$out"

  hr "run $out (from bytecode)"
  tsv run "$out"

  rm -f "$out"
}

case "${1-all}" in
  all)
    cmd_test
    cmd_build_toolchain
    cmd_examples
    hr "pipeline demo"
    cmd_demo examples/fib.tsv
    hr "done"
    ;;
  build-toolchain)
    cmd_build_toolchain
    ;;
  test)
    cmd_test
    ;;
  examples)
    cmd_examples
    ;;
  demo)
    [ $# -ge 2 ] || { echo "usage: $0 demo <file.tsv>" >&2; exit 2; }
    cmd_demo "$2"
    ;;
  clean)
    rm -rf bin
    rm -f examples/*.tsvc
    echo "removed bin/ and generated .tsvc files"
    ;;
  run | build | disasm)
    tsv "$@"
    ;;
  -h | --help | help)
    sed -n '3,14p' "$0" | sed 's|^# \{0,1\}||'
    ;;
  *)
    echo "unknown command: $1" >&2
    echo "try: $0 --help" >&2
    exit 2
    ;;
esac
