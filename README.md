# Go client for Outline

[![Go Reference](https://pkg.go.dev/badge/github.com/AlekseyLobanov/go-outline-api.svg)](https://pkg.go.dev/github.com/AlekseyLobanov/go-outline-api)
[![Client checks](https://github.com/AlekseyLobanov/go-outline-api/actions/workflows/test.yml/badge.svg?event=push)](https://github.com/AlekseyLobanov/go-outline-api/actions/workflows/test.yml)
[![Coverage](https://coveralls.io/repos/github/AlekseyLobanov/go-outline-api/badge.svg?branch=master)](https://coveralls.io/github/AlekseyLobanov/go-outline-api?branch=master)
[![Version](https://img.shields.io/github/v/tag/AlekseyLobanov/go-outline-api?sort=semver)](https://github.com/AlekseyLobanov/go-outline-api/tags)
[![License: AGPL-3.0-only](https://img.shields.io/badge/license-AGPL--3.0--only-blue)](LICENSE)

A typed Go client for Outline v1.13.0. Use the high-level API for documents, collections and attachments, or call individual RPCs through the `raw` package.

## Installation

Requires Go 1.24 or newer.

```sh
go get github.com/AlekseyLobanov/go-outline-api@v1.1.1
```

## Quick start

Save this as `main.go` in your application. Set `OUTLINE_URL` to your Outline
instance URL and provide `OUTLINE_TOKEN` through the process environment or your
secret manager. This example only reads the authenticated identity.

```go
package main

import (
    "context"
    "fmt"
    "log"
    "os"
    "time"

    outline "github.com/AlekseyLobanov/go-outline-api"
)

func main() {
    baseURL, token := os.Getenv("OUTLINE_URL"), os.Getenv("OUTLINE_TOKEN")
    if baseURL == "" || token == "" {
        log.Fatal("OUTLINE_URL and OUTLINE_TOKEN are required")
    }
    ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
    defer cancel()

    client, err := outline.New(baseURL, outline.WithToken(token))
    if err != nil {
        log.Fatal("invalid Outline client configuration")
    }
    identity, err := client.Auth.Info(ctx)
    if err != nil {
        log.Fatal("auth.info failed; check configuration, permissions and server health")
    }
    fmt.Printf("user=%s workspace=%s\n", identity.User.ID, identity.Team.ID)
}
```

```sh
go run .
```

## Features

- Search and page through documents, or iterate over results as you need them.
- Edit Markdown with revision checks to detect concurrent changes.
- Stream attachments to and from Go readers and writers.
- Call all 153 RPCs from the pinned specification and two additional document relationship RPCs.
- Observe RPC timing and correlation IDs. Enable rate limiting or a circuit breaker through the optional `resilience` package.

## Documentation

[Usage guide](docs/usage.md) · [Runnable examples](examples/README.md) · [API reference](https://pkg.go.dev/github.com/AlekseyLobanov/go-outline-api) · [Changelog](CHANGELOG.md)

## Tests

Run the Go tests from the repository root:

```sh
go test ./...
```

Run all checks, including Docker-based integration tests:

```sh
make check && make integration
```

See [Testing](docs/testing.md) for requirements and individual commands.
