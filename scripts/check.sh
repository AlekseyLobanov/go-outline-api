#!/bin/sh
# Run from the module root with a Go compiler, a C compiler and Python 3.
set -eu
# Inherited credentials never enable live tests in the autonomous gate.
export INTEGRATION_TESTS=0 INTEGRATION_TESTS_WRITE=0 INTEGRATION_TESTS_DISPOSABLE=0
test -z "$(gofmt -l .)" || { gofmt -l .; exit 1; }
go vet ./...
go test -mod=readonly -count=1 -race -covermode=atomic -coverprofile=coverage.out ./...
python3 scripts/coverage.py coverage.out
PYTHONDONTWRITEBYTECODE=1 python3 -m unittest discover -s scripts -p 'test_*.py'
go mod tidy -diff
python3 tools/generate.py --check
