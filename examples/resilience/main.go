package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"time"

	outline "github.com/AlekseyLobanov/go-outline-api"
	"github.com/AlekseyLobanov/go-outline-api/resilience"
)

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := run(ctx, os.Stderr, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "resilience demo failed")
		os.Exit(1)
	}
}

func run(ctx context.Context, logs, metrics io.Writer) error {
	// Deliberate 503s are local: do not exhaust quotas or break a live Outline.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(503)
		_, _ = io.WriteString(w, "server-private-body")
	}))
	defer server.Close()
	var mu sync.Mutex
	for _, enableBreaker := range []bool{false, true} {
		cfg := resilience.DefaultConfig()
		cfg.InFlight.Enabled = !enableBreaker // Max=3 without CB, then CB without in-flight.
		cfg.InFlight.Max = 3
		cfg.Breaker.Enabled = enableBreaker
		cfg.Rate.Burst = 2 // Rate stays disabled. Enable it independently when needed.
		cfg.Observer = func(ctx context.Context, e resilience.Event) {
			ids, _ := outline.RequestIDsFromContext(ctx)
			mu.Lock()
			defer mu.Unlock()
			fmt.Fprintf(logs, "kind=%q operation=%q state=%q reason=%q session=%q request=%q trace=%q\n", e.Kind, e.Operation, e.State, e.Reason, ids.SessionID, ids.RequestID, ids.TraceID)
			// Sample only: aggregate with your own metrics library; UUIDs are not labels.
			fmt.Fprintf(metrics, "outline_logical_event{kind=%q,operation=%q,state=%q} 1\n", e.Kind, e.Operation, e.State)
		}
		controller, err := resilience.New(cfg)
		if err != nil {
			return fmt.Errorf("configure controller: %w", err)
		}
		doer, err := controller.Wrap(server.Client())
		if err != nil {
			return fmt.Errorf("configure transport: %w", err)
		}
		client, err := outline.New(server.URL, outline.WithHTTPClient(doer))
		if err != nil {
			return fmt.Errorf("configure client: %w", err)
		}
		for i := 0; i < 6; i++ {
			resp, err := client.Raw().Do(ctx, "auth.info", nil, "", "")
			if enableBreaker && i == 5 {
				if !errors.Is(err, resilience.ErrCircuitOpen) {
					return errors.New("expected a local circuit refusal")
				}
				continue
			}
			if err != nil {
				return fmt.Errorf("perform logical RPC: %w", err)
			}
			// A raw response, even 503, belongs to the caller. Always close its body.
			resp.Body.Close()
		}
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		_, err = client.Raw().Do(canceled, "auth.info", nil, "", "")
		if !errors.Is(err, context.Canceled) {
			return errors.New("expected context cancellation before admission")
		}
	}
	return nil
}
