package outline_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	outline "github.com/AlekseyLobanov/go-outline-api"
	"github.com/AlekseyLobanov/go-outline-api/raw"
)

// All mutations target the temporary collection and group created by this scenario.
func checkCollectionLifecycle(t *testing.T, ctx context.Context, c *outline.Client, r *report) {
	t.Helper()
	r.check(t, "collection_lifecycle_and_group_access", []string{
		"collections.create", "collections.info", "collections.update", "collections.archive",
		"collections.restore", "collections.duplicate", "collections.delete", "collections.add_group",
		"collections.group_memberships", "collections.remove_group",
	}, func(t *testing.T) {
		var collection struct{ ID, Name string }
		name := "SDK lifecycle source"
		data := namedEnvelope(t, ctx, c.Raw(), "collections.create", params{"name": name})
		if err := json.Unmarshal(data, &collection); err != nil || collection.ID == "" || collection.Name != name {
			t.Fatalf("new collection identity: %v", err)
		}
		collectionID := collection.ID
		id := params{"id": collectionID}
		changed := "SDK renamed collection"
		namedEnvelope(t, ctx, c.Raw(), "collections.update", params{"id": collectionID, "name": changed})
		data = namedEnvelope(t, ctx, c.Raw(), "collections.info", id)
		if err := json.Unmarshal(data, &collection); err != nil || collection.Name != changed {
			t.Fatalf("renamed collection did not persist: %v", err)
		}
		var group struct{ Data struct{ ID string } }
		mustCall(t, ctx, c, "groups.create", params{"name": "SDK collection readers " + r.runID}, &group)
		if group.Data.ID == "" {
			t.Fatal("missing fixture group ID")
		}
		membership := params{"id": collectionID, "groupId": group.Data.ID, "permission": "read"}
		namedEnvelope(t, ctx, c.Raw(), "collections.add_group", membership)
		hasGroup := func() bool {
			t.Helper()
			var result struct{ GroupMemberships []struct{ GroupID string } }
			data := namedEnvelope(t, ctx, c.Raw(), "collections.group_memberships", id)
			if err := json.Unmarshal(data, &result); err != nil {
				t.Fatal(err)
			}
			for _, row := range result.GroupMemberships {
				if row.GroupID == group.Data.ID {
					return true
				}
			}
			return false
		}
		if !hasGroup() {
			t.Fatal("added group absent from collection memberships")
		}
		namedEnvelope(t, ctx, c.Raw(), "collections.remove_group", params{"id": collectionID, "groupId": group.Data.ID})
		if hasGroup() {
			t.Fatal("removed group still in collection memberships")
		}
		mustCall(t, ctx, c, "groups.delete", params{"id": group.Data.ID}, nil)

		copy := namedEnvelope(t, ctx, c.Raw(), "collections.duplicate", params{"id": collectionID, "name": "SDK copy"})
		var cloned struct{ ID, Name string }
		if err := json.Unmarshal(copy, &cloned); err != nil || cloned.ID == "" || cloned.ID == collectionID || cloned.Name != "SDK copy" {
			t.Fatalf("duplicate has invalid identity or title: %v", err)
		}
		archive := namedEnvelope(t, ctx, c.Raw(), "collections.archive", id)
		var archived struct{ ArchivedAt *string }
		if err := json.Unmarshal(archive, &archived); err != nil || archived.ArchivedAt == nil {
			t.Fatalf("missing archive timestamp: %v", err)
		}
		namedEnvelope(t, ctx, c.Raw(), "collections.restore", id)
		restored, err := c.Raw().CollectionsInfo(ctx, raw.CollectionsInfoRequest{Id: collectionID})
		if err != nil || restored.Body.Data == nil || restored.Body.Data.ArchivedAt.IsSpecified() && !restored.Body.Data.ArchivedAt.IsNull() {
			t.Fatalf("restore did not clear archivedAt: %v", err)
		}
		namedEnvelope(t, ctx, c.Raw(), "collections.delete", params{"id": cloned.ID})
		_, err = c.Raw().CollectionsInfo(ctx, raw.CollectionsInfoRequest{Id: cloned.ID})
		if !errors.Is(err, outline.ErrNotFound) && !errors.Is(err, outline.ErrForbidden) {
			t.Fatalf("lookup after deleting copy: %v", err)
		}
	})
}
