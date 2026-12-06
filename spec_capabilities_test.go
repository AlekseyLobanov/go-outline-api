package outline_test

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/AlekseyLobanov/go-outline-api/raw"
)

// A newly generated RPC must not silently disappear from the release inventory.
func TestCapabilityManifest(t *testing.T) {
	data, err := os.ReadFile("spec/capabilities.json")
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		ServerVersion string `json:"server_version"`
		Operations    map[string]struct {
			Sources   []string `json:"sources"`
			Auth      string   `json:"auth"`
			Edition   string   `json:"edition"`
			Effect    string   `json:"effect"`
			Scenarios []string `json:"scenarios"`
			Exception *struct {
				Reason string `json:"reason"`
				Source string `json:"source"`
			} `json:"exception"`
		} `json:"operations"`
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.ServerVersion != "1.13.0" {
		t.Fatal("capability manifest must identify the supported server")
	}
	var names []string
	for name, entry := range manifest.Operations {
		names = append(names, name)
		if len(entry.Sources) == 0 || entry.Auth == "" || entry.Edition == "" {
			t.Errorf("%s: source, authorization and edition are required", name)
		}
		if entry.Effect != "read" && entry.Effect != "write" && entry.Effect != "global" {
			t.Errorf("%s: missing read/write/global effect", name)
		}
		if entry.Exception != nil && (entry.Exception.Reason == "" || entry.Exception.Source == "") {
			t.Errorf("%s: exclusion requires a reason and evidence source", name)
		}
		if len(entry.Scenarios) == 0 && entry.Exception == nil {
			t.Errorf("%s: needs an execution scenario or explicit exception", name)
		}
		for _, scenario := range entry.Scenarios {
			if !strings.HasPrefix(scenario, "TestIntegration/") || strings.HasSuffix(scenario, "/") {
				t.Errorf("%s: scenario must name a concrete TestIntegration subtest", name)
			}
		}
	}
	slices.Sort(names)
	if !slices.Equal(names, raw.Operations()) {
		t.Fatalf("manifest inventory differs from raw.Operations: %d versus %d", len(names), len(raw.Operations()))
	}
}
