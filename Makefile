# Prefer whatever Go is on PATH; tsv.sh has the full search logic.
GO ?= go

# Never download a toolchain: go.mod targets 1.21 and any newer Go works.
export GOTOOLCHAIN = local

BIN = bin/tsv

.PHONY: build install test vet fmt check examples bench docs clean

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

# bench times bench/*.tsv on tsv and, if installed, on Node.
# ponytail: types are stripped with sed (only ": number"); use a real stripper if benches grow.
bench: build
	@for f in bench/*.tsv; do \
		echo "== $$f"; \
		bash -c "time $(BIN) run $$f >/dev/null" 2>&1 | grep real | sed 's/real/tsv /'; \
		if command -v node >/dev/null; then \
			sed 's/: number//g' $$f | bash -c "time node - >/dev/null" 2>&1 | grep real | sed 's/real/node/'; \
		fi; \
	done

# docs serves the Mintlify site in docs/ on http://localhost:3000.
docs:
	cd docs && npx -y mint@4.3.87 dev

clean:
	rm -rf bin
	rm -f examples/*.tsvc
