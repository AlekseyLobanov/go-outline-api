package outline

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/AlekseyLobanov/go-outline-api/resilience"
)

func TestAPICorrelationDoesNotReachStorage(t *testing.T) {
	var storageCalls, apiCalls, hooks atomic.Int32
	storage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		storageCalls.Add(1)
		for _, key := range []string{HeaderSessionID, HeaderRequestID, HeaderTraceID, "Authorization", "Cookie"} {
			if _, ok := r.Header[http.CanonicalHeaderKey(key)]; ok {
				t.Errorf("storage received %s", key)
			}
		}
		if r.Method == "PUT" {
			data, _ := io.ReadAll(r.Body)
			if string(data) != "payload" {
				t.Error(string(data))
			}
			w.WriteHeader(204)
		} else {
			_, _ = io.WriteString(w, "payload")
		}
	}))
	defer storage.Close()
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apiCalls.Add(1)
		if r.Header.Get(HeaderSessionID) != "session" || r.Header.Get(HeaderTraceID) != "trace" || r.Header.Get(HeaderRequestID) == "" || r.Header.Get("Authorization") != "Bearer test-token" {
			t.Error("missing API correlation/credentials")
		}
		if r.URL.Path == "/api/attachments.create" {
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"mode": "put", "url": storage.URL + "/object?signature=secret", "attachment": map[string]string{"id": "attachment"}}})
		} else if r.URL.Path == "/api/attachments.redirect" {
			w.Header().Set("Location", storage.URL+"/object?signature=secret")
			w.WriteHeader(302)
		} else {
			t.Error(r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer api.Close()
	apiController, _ := resilience.New(resilience.Config{})
	apiDoer, _ := apiController.Wrap(api.Client())
	storageController, _ := resilience.New(resilience.Config{})
	storageDoer, _ := storageController.WrapStorage(storage.Client())
	client, err := New(api.URL, WithHTTPClient(apiDoer), WithStorageHTTPClient(storageDoer), WithToken("test-token"), WithObserver(func(ctx context.Context, e RequestEvent) {
		ids, ok := RequestIDsFromContext(ctx)
		if !ok || ids.SessionID != "session" || ids.TraceID != "trace" {
			t.Error("hook missing IDs")
		}
		hooks.Add(1)
	}))
	if err != nil {
		t.Fatal(err)
	}
	ctx := ContextWithTraceID(ContextWithSessionID(t.Context(), "session"), "trace")
	if _, err = client.Attachments.Upload(ctx, UploadOptions{Name: "note.txt", ContentType: "text/plain", Size: 7}, strings.NewReader("payload")); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err = client.Attachments.Download(ctx, "attachment", &out); err != nil {
		t.Fatal(err)
	}
	if out.String() != "payload" || storageCalls.Load() != 2 || apiCalls.Load() != 2 || hooks.Load() != 2 {
		t.Fatal(out.String(), storageCalls.Load(), apiCalls.Load(), hooks.Load())
	}
}

func TestFacadeAutomaticSessionSharedWithRaw(t *testing.T) {
	var sessions []string
	client, err := New("https://example.test", WithHTTPClient(correlationDoer(func(r *http.Request) (*http.Response, error) {
		sessions = append(sessions, r.Header.Get(HeaderSessionID))
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"data":{"user":{},"team":{}}}`))}, nil
	})))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = client.Auth.Info(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err = client.Raw().Call(t.Context(), "auth.info", nil, nil); err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 2 || sessions[0] == "" || sessions[0] != sessions[1] {
		t.Fatal(sessions)
	}
}
