package outline_test

import (
	"context"
	"os"
	"testing"
	"time"

	outline "github.com/AlekseyLobanov/go-outline-api"
	"github.com/AlekseyLobanov/go-outline-api/raw"
)

// TestIntegration never connects without the explicit primary opt-in flag.
func TestIntegration(t *testing.T) {
	cfg, err := loadIntegrationConfig(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.enabled {
		t.Skip("INTEGRATION_TESTS is disabled")
	}
	timeout := 2 * time.Minute
	if cfg.write {
		timeout = 6 * time.Minute
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	doer := newIntegrationDoer(false)
	c, err := outline.New(cfg.base, outline.WithToken(cfg.token), outline.WithHTTPClient(doer))
	if err != nil {
		t.Fatal("cannot initialize integration client")
	}
	if !t.Run("read", func(t *testing.T) { checkReadIntegration(t, ctx, c, cfg) }) {
		return
	}
	t.Run("write", func(t *testing.T) {
		if !cfg.write {
			t.Skip("INTEGRATION_TESTS_WRITE is disabled")
		}
		if err := preflightIntegrationWrite(ctx, c, cfg); err != nil {
			t.Fatal(err)
		}
		doer.write = true
		t.Cleanup(func() { doer.cleanup(t, c) })
		r := &report{disposable: cfg.disposable, fixtures: doer, runID: time.Now().UTC().Format("150405.000000000")}
		checkWriteIntegration(t, ctx, c, r)
	})
}

func preflightIntegrationWrite(ctx context.Context, c *outline.Client, cfg integrationConfig) error {
	who, err := c.Auth.Info(ctx)
	if err != nil {
		return integrationFailure("write authentication")
	}
	if who.Team.ID != cfg.workspaceID {
		return integrationFailure("OUTLINE_TEST_WORKSPACE_ID mismatch")
	}
	coll, err := c.Raw().CollectionsInfo(ctx, raw.CollectionsInfoRequest{Id: cfg.collectionID})
	if err != nil || coll.Body.Data == nil || coll.Body.Data.Id == nil || *coll.Body.Data.Id != cfg.collectionID {
		return integrationFailure("OUTLINE_TEST_COLLECTION_ID inaccessible")
	}
	return nil
}
