#!/bin/sh
# Run from the SDK root with a Go compiler, a C compiler and Python 3.
set -eu
test -z "$(gofmt -l .)" || { gofmt -l .; exit 1; }
go vet ./...
go test -mod=readonly -race -covermode=atomic -coverprofile=coverage.out ./...
python3 scripts/coverage.py coverage.out
