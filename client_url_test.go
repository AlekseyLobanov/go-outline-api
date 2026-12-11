package outline_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	outline "github.com/AlekseyLobanov/go-outline-api"
	"github.com/AlekseyLobanov/go-outline-api/raw"
)

func TestConstructorsValidateBaseURLAndRoute(t *testing.T) {
	constructors := map[string]func(string) (*raw.Client, error){
		"raw": func(base string) (*raw.Client, error) { return raw.New(base) },
		"facade": func(base string) (*raw.Client, error) {
			c, err := outline.New(base)
			if err != nil {
				return nil, err
			}
			return c.Raw(), nil
		},
	}
	for name, newClient := range constructors {
		t.Run(name, func(t *testing.T) {
			for _, tc := range []struct{ suffix, path string }{
				{"?", ""}, {"/api?", ""}, {"/prefix/api?", ""}, {"?key=value", ""}, {"/api?key=value", ""},
				{"", "/api/auth.info"}, {"/", "/api/auth.info"}, {"/api", "/api/auth.info"}, {"/api/", "/api/auth.info"},
				{"/prefix", "/prefix/api/auth.info"}, {"/prefix/", "/prefix/api/auth.info"}, {"/prefix/api", "/prefix/api/auth.info"}, {"/prefix/api/", "/prefix/api/auth.info"},
			} {
				t.Run(tc.suffix, func(t *testing.T) {
					calls := 0
					server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						calls++
						if r.URL.Path != tc.path || r.URL.RawQuery != "" || r.URL.ForceQuery {
							t.Errorf("unexpected request URL %s", r.URL)
						}
						w.Header().Set("Content-Type", "application/json")
						fmt.Fprint(w, `{"data":{}}`)
					}))
					defer server.Close()
					c, err := newClient(server.URL + tc.suffix)
					if tc.path == "" {
						if err == nil || c != nil {
							t.Fatal("query in base URL was accepted")
						}
						if calls != 0 {
							t.Fatal("invalid URL sent a request")
						}
						return
					}
					if err != nil {
						t.Fatal(err)
					}
					if err := c.Call(context.Background(), "auth.info", struct{}{}, nil); err != nil {
						t.Fatal(err)
					}
					if calls != 1 {
						t.Fatalf("got %d requests, want one", calls)
					}
				})
			}
		})
	}
}
