package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"sync"
	"time"

	outline "github.com/AlekseyLobanov/go-outline-api"
)

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := run(ctx, os.Getenv, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "hooks: auth.info failed; check URL, token and server health")
		os.Exit(1)
	}
}

func run(ctx context.Context, getenv func(string) string, metrics, logs io.Writer) error {
	for _, key := range []string{"OUTLINE_URL", "OUTLINE_TOKEN"} {
		if getenv(key) == "" {
			return fmt.Errorf("%s is required", key)
		}
	}
	// The observer can run concurrently. Serialize writes even when a caller
	// supplies a writer that is not safe for concurrent use.
	var mu sync.Mutex
	observer := func(ctx context.Context, event outline.RequestEvent) {
		mu.Lock()
		defer mu.Unlock()
		if event.Outcome != "success" {
			ids, _ := outline.RequestIDsFromContext(ctx)
			fmt.Fprintf(logs, "outline RPC headers: operation=%s status=%d outcome=%s session=%q request=%q trace=%q\n", event.Operation, event.StatusCode, event.Outcome, ids.SessionID, ids.RequestID, ids.TraceID)
		}
		// This is a demonstration sample, not a Prometheus exporter. A real
		// integration would aggregate events with its chosen metrics library.
		fmt.Fprintf(metrics, "outline_rpc_header_duration_seconds{operation=%q,outcome=%q,status=\"%d\"} %g\n", event.Operation, event.Outcome, event.StatusCode, event.Duration.Seconds())
	}
	client, err := outline.New(getenv("OUTLINE_URL"), outline.WithToken(getenv("OUTLINE_TOKEN")), outline.WithObserver(observer))
	if err != nil {
		return fmt.Errorf("configure Outline client: %w", err)
	}
	// The observer reports HTTP headers or transport errors. A later body read
	// or decode may still fail; check the method's returned error as well.
	if _, err := client.Auth.Info(ctx); err != nil {
		fmt.Fprintln(logs, "auth.info did not complete successfully; header outcome alone is insufficient")
		return fmt.Errorf("read authenticated identity: %w", err)
	}
	return nil
}
