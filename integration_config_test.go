package outline_test

import (
	"strings"
	"testing"
)

func TestIntegrationConfiguration(t *testing.T) {
	for _, tc := range []struct {
		name                       string
		env                        map[string]string
		enabled, write, disposable bool
		failure                    string
	}{
		{name: "disabled ignores inherited credentials", env: map[string]string{"OUTLINE_URL": "https://secret.invalid", "OUTLINE_TOKEN": "secret"}},
		{name: "zero ignores invalid write", env: map[string]string{"INTEGRATION_TESTS": "0", "INTEGRATION_TESTS_WRITE": "bad"}},
		{name: "invalid flag", env: map[string]string{"INTEGRATION_TESTS": "true"}, failure: "INTEGRATION_TESTS"},
		{name: "missing URL", env: map[string]string{"INTEGRATION_TESTS": "1"}, failure: "OUTLINE_URL"},
		{name: "missing token", env: map[string]string{"INTEGRATION_TESTS": "1", "OUTLINE_URL": "https://outline.invalid"}, failure: "OUTLINE_TOKEN"},
		{name: "read", env: integrationEnv(nil), enabled: true},
		{name: "invalid URL", env: integrationEnv(map[string]string{"OUTLINE_URL": "https://secret:password@outline.invalid?token=secret"}), failure: "OUTLINE_URL"},
		{name: "invalid scheme", env: integrationEnv(map[string]string{"OUTLINE_URL": "file:///secret"}), failure: "OUTLINE_URL"},
		{name: "URL fragment", env: integrationEnv(map[string]string{"OUTLINE_URL": "https://outline.invalid/#secret"}), failure: "OUTLINE_URL"},
		{name: "invalid write", env: integrationEnv(map[string]string{"INTEGRATION_TESTS_WRITE": "yes"}), failure: "INTEGRATION_TESTS_WRITE"},
		{name: "write needs workspace", env: integrationEnv(map[string]string{"INTEGRATION_TESTS_WRITE": "1"}), failure: "OUTLINE_TEST_WORKSPACE_ID"},
		{name: "write needs collection", env: integrationEnv(map[string]string{"INTEGRATION_TESTS_WRITE": "1", "OUTLINE_TEST_WORKSPACE_ID": "team"}), failure: "OUTLINE_TEST_COLLECTION_ID"},
		{name: "write", env: integrationEnv(map[string]string{"INTEGRATION_TESTS_WRITE": "1", "OUTLINE_TEST_WORKSPACE_ID": "team", "OUTLINE_TEST_COLLECTION_ID": "collection"}), enabled: true, write: true},
		{name: "invalid disposable", env: integrationEnv(map[string]string{"INTEGRATION_TESTS_DISPOSABLE": "yes"}), failure: "INTEGRATION_TESTS_DISPOSABLE"},
		{name: "disposable needs write", env: integrationEnv(map[string]string{"INTEGRATION_TESTS_DISPOSABLE": "1"}), failure: "INTEGRATION_TESTS_DISPOSABLE"},
		{name: "disposable", env: integrationEnv(map[string]string{"INTEGRATION_TESTS_WRITE": "1", "OUTLINE_TEST_WORKSPACE_ID": "team", "OUTLINE_TEST_COLLECTION_ID": "collection", "INTEGRATION_TESTS_DISPOSABLE": "1"}), enabled: true, write: true, disposable: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := loadIntegrationConfig(func(k string) string { return tc.env[k] })
			if tc.failure != "" {
				if err == nil || !strings.Contains(err.Error(), tc.failure) || strings.Contains(err.Error(), "secret") {
					t.Fatalf("configuration should name only %s", tc.failure)
				}
				return
			}
			if err != nil || cfg.enabled != tc.enabled || cfg.write != tc.write || cfg.disposable != tc.disposable {
				t.Fatalf("wrong enablement: %+v error=%v", cfg, err)
			}
		})
	}
}

func integrationEnv(extra map[string]string) map[string]string {
	env := map[string]string{"INTEGRATION_TESTS": "1", "OUTLINE_URL": "https://outline.invalid", "OUTLINE_TOKEN": "secret"}
	for k, v := range extra {
		env[k] = v
	}
	return env
}
