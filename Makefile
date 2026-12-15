# Prefer whatever Go is on PATH; tsv.sh has the full search logic.
GO ?= go

# Never download a toolchain: go.mod targets 1.26 (quic-go's floor) and any newer Go works.
export GOTOOLCHAIN = local

BIN = bin/tsv

.PHONY: build install test vet fmt check examples bench pgo docs clean

# build produces one static binary holding both the compiler and the VM.
build:
	./tsv.sh build-toolchain

install:
	$(GO) install ./cli

test:
	$(GO) test ./... -count=1

vet:
	$(GO) vet ./...

fmt:
	$(GO) fmt ./...

check:
	./tsv.sh test

examples:
	./tsv.sh examples

# bench runs bench/*.tsv on tsv and, when installed, on Node, Python and Go,
# reporting wall time, CPU time (user/sys) and peak memory (max RSS).
# tsv is measured on the precompiled .tsvc so the number is the VM alone;
# Node runs a .ts copy of the .tsv (Node 24 strips the types natively);
# Python and Go use the twins bench/<name>.py and bench/<name>.go (Go time
# includes `go run` compilation).
# ponytail: needs GNU time (/usr/bin/time).
TIME = /usr/bin/time -f '%es wall  %Us user  %Ss sys  %MKB rss'
bench: build
	@for f in bench/*.tsv; do \
		b=$${f%.tsv}; echo "== $$f"; \
		$(BIN) build $$f >/dev/null; \
		$(TIME) $(BIN) run $$b.tsvc 2>&1 >/dev/null | sed 's/^/tsv     /'; \
		if command -v node >/dev/null; then \
			cp $$f $$b.ts; \
			$(TIME) node $$b.ts 2>&1 >/dev/null | sed 's/^/node    /'; \
			rm -f $$b.ts; \
		fi; \
		if [ -f $$b.py ] && command -v python3 >/dev/null; then \
			$(TIME) python3 $$b.py 2>&1 >/dev/null | sed 's/^/python  /'; \
		fi; \
		if [ -f $$b.go ]; then \
			$(TIME) $(GO) run $$b.go 2>&1 >/dev/null | sed 's/^/go      /'; \
		fi; \
	done

# pgo profiles every bench program into cli/default.pgo, which `go build`
# picks up by itself (-pgo=auto). Any failure leaves the old profile intact
# and no bench/*.prof behind.
pgo: build
	@set -e; rm -f bench/*.prof; \
	trap 'rm -f bench/*.prof cli/default.pgo.tmp' EXIT; \
	for f in bench/*.tsv; do \
		b=$${f%.tsv}; \
		$(BIN) build $$f >/dev/null; \
		TSV_CPUPROFILE=$$b.prof $(BIN) run $$b.tsvc >/dev/null; \
	done; \
	$(GO) tool pprof -proto bench/*.prof > cli/default.pgo.tmp; \
	mv cli/default.pgo.tmp cli/default.pgo

# docs serves the Mintlify site in docs/ on http://localhost:3000.
docs:
	cd docs && npx -y mint@4.3.87 dev

clean:
	rm -rf bin
	rm -f examples/*.tsvc bench/*.tsvc bench/*.ts bench/*.prof
