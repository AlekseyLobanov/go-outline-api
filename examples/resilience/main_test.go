package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
)

func TestRunDemonstratesIndependentPolicies(t *testing.T) {
	var logs, metrics bytes.Buffer
	if err := run(t.Context(), &logs, &metrics); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`kind="admitted"`, `kind="released"`, `state="open"`, `reason="circuit_open"`, `reason="canceled"`, `request="`} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("missing %s in %s", want, logs.String())
		}
	}
	if !strings.Contains(metrics.String(), `operation="auth.info"`) {
		t.Fatal(metrics.String())
	}
	for _, bad := range []string{"request=", "trace=", "session=", "http://", "server-private-body"} {
		if strings.Contains(metrics.String(), bad) {
			t.Fatalf("unsafe metric labels: %s", metrics.String())
		}
	}
	if strings.Contains(logs.String(), "server-private-body") {
		t.Fatal("body logged")
	}
}

func TestRunPreservesCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := run(ctx, &bytes.Buffer{}, &bytes.Buffer{}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
