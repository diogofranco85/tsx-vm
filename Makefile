# Prefer whatever Go is on PATH; tsv.sh has the full search logic.
GO ?= go

# Never download a toolchain: go.mod targets 1.21 and any newer Go works.
export GOTOOLCHAIN = local

BIN = bin/tsv

.PHONY: build install test vet fmt check examples docs clean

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

# docs serves the Mintlify site in docs/ on http://localhost:3000.
docs:
	cd docs && npx -y mint@4.3.87 dev

clean:
	rm -rf bin
	rm -f examples/*.tsvc
