# ewap development aid: gates for humans and AI agents.
# The canonical commands are the "gates" listed in AGENTS.md; this file just
# wires them up.

.PHONY: build vet test lint fmt check ci

build:
	go build ./...

vet:
	go vet ./...

test:
	go test ./... -race

lint:
	golangci-lint run ./...

fmt:
	gofmt -l .

# check is the same set the repo CI runs.
check: fmt build vet test