package main

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Catch an unregistered observer, mislabeled HTTP failure, or logging the
// server response (which may contain private content) instead of safe fields.
func TestRunObservesHeadersAndSanitizesErrors(t *testing.T) {
	for _, status := range []int{200, 403} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/auth.info" {
					t.Error(r.URL.Path)
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(status)
				if status == 200 {
					fmt.Fprint(w, `{"data":{"user":{"id":"user"},"team":{"id":"workspace"}}}`)
				} else {
					fmt.Fprint(w, `{"error":"forbidden","message":"server-secret"}`)
				}
			}))
			defer server.Close()
			var metrics, logs bytes.Buffer
			env := map[string]string{"OUTLINE_URL": server.URL, "OUTLINE_TOKEN": "test-token"}
			err := run(context.Background(), func(k string) string { return env[k] }, &metrics, &logs)
			if (err != nil) != (status == 403) {
				t.Fatalf("error %v", err)
			}
			if !strings.Contains(metrics.String(), `outline_rpc_header_duration_seconds{operation="auth.info"`) || !strings.Contains(metrics.String(), fmt.Sprintf(`status="%d"`, status)) {
				t.Errorf("metric: %q", metrics.String())
			}
			if status == 403 && (!strings.Contains(logs.String(), "operation=auth.info") || !strings.Contains(logs.String(), "status=403")) {
				t.Errorf("logs: %q", logs.String())
			}
			for _, secret := range []string{"server-secret", "test-token"} {
				if strings.Contains(logs.String()+metrics.String(), secret) {
					t.Errorf("leaked %q", secret)
				}
			}
		})
	}
}

func TestRunRejectsMissingConfiguration(t *testing.T) {
	for _, missing := range []string{"OUTLINE_URL", "OUTLINE_TOKEN"} {
		err := run(context.Background(), func(k string) string {
			if k == missing {
				return ""
			}
			return "unused"
		}, &bytes.Buffer{}, &bytes.Buffer{})
		if err == nil || !strings.Contains(err.Error(), missing) {
			t.Fatalf("missing %s: %v", missing, err)
		}
	}
}

func TestRunLogsCorrelationWithoutMetricLabels(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Request-Id") == "" {
			t.Error("missing correlation")
		}
		w.WriteHeader(503)
	}))
	defer server.Close()
	var logs, metrics bytes.Buffer
	_ = run(t.Context(), func(k string) string {
		if k == "OUTLINE_URL" {
			return server.URL
		}
		return "test-token"
	}, &metrics, &logs)
	if !strings.Contains(logs.String(), "request=") || !strings.Contains(logs.String(), "session=") {
		t.Fatal(logs.String())
	}
	if strings.Contains(metrics.String(), "request=") || strings.Contains(metrics.String(), "session=") {
		t.Fatal(metrics.String())
	}
}
