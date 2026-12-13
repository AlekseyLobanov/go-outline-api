# Testing

Run these commands from the module root.

| Command | What it runs | Requirements |
| --- | --- | --- |
| `go test ./...` | Go package tests. Live tests are disabled by default. | Go 1.24 or newer |
| `make check` | Formatting checks, vet, race tests, coverage checks, Python tests, module tidiness and generated file verification. | Make, Go, a C compiler and Python 3. Use Go 1.24.3 or newer to build the pinned generator. |
| `make integration` | API and file transfer tests against fresh Outline installations. The runner provisions its own instances and credentials. | Make, Python 3.9+, Git, Docker CLI, access to a Linux Docker Engine and network access for downloads |
| `make check && make integration` | The complete check and integration suites, in order. | Requirements for both commands above |

## Coverage

`make check` writes a Go coverage profile to `coverage.out`. Each package must reach 70% statement coverage for all code and for handwritten code. To inspect the profile by function, run:

```sh
go tool cover -func=coverage.out
```

The README badge links to the Coveralls line coverage report for the default branch.
