package outline_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	outline "github.com/AlekseyLobanov/go-outline-api"
	"github.com/AlekseyLobanov/go-outline-api/raw"
)

type fixtureUser struct {
	ID, Name, Email, Role string
	IsSuspended           bool
}

func userData(t *testing.T, ctx context.Context, c *outline.Client, op string, input params) fixtureUser {
	t.Helper()
	var reply struct{ Data fixtureUser }
	mustCall(t, ctx, c, op, input, &reply)
	return reply.Data
}

// New workspaces have no SMTP transport. Suppression additionally prevents
// the app from even scheduling the invite email for the private test identity.
func checkAdminFixture(t *testing.T, ctx context.Context, c *outline.Client, r *report, collID, docID string) {
	t.Helper()
	r.check(t, "workspace_configuration", []string{"auth.config", "users.info"}, func(t *testing.T) {
		config, err := c.Raw().AuthConfig(ctx)
		if err != nil || config.Body.Data == nil || config.Body.Data.Name == nil || config.Body.Data.Providers == nil {
			t.Fatalf("wrong workspace config: %v", err)
		}
		who := userData(t, ctx, c, "users.info", params{})
		if who.ID == "" || who.Role != "admin" {
			t.Fatal("fixture API key must identify workspace admin")
		}
	})
	var member fixtureUser
	if !r.check(t, "create_local_fixture_member", []string{"users.invite", "users.info"}, func(t *testing.T) {
		address := fmt.Sprintf("member-%d@example.invalid", time.Now().UnixNano())
		suppress := true
		reply, err := c.Raw().UsersInvite(ctx, raw.UsersInviteRequest{
			Invites:       []raw.Invite{{Name: "SDK test member", Email: address, Role: raw.UserRoleMember}},
			SuppressEmail: &suppress,
		})
		if err != nil || reply.Body.Data == nil || reply.Body.Data.Users == nil || len(*reply.Body.Data.Users) != 1 {
			t.Fatalf("expected one new local member: %v", err)
		}
		newID := (*reply.Body.Data.Users)[0].Id
		if newID == nil || *newID == "" {
			t.Fatal("missing invited user ID")
		}
		member = userData(t, ctx, c, "users.info", params{"id": *newID})
		if member.ID != *newID || member.Email != address || member.Role != "member" {
			t.Fatal("could not verify fixture member")
		}
	}) {
		return
	}

	r.check(t, "group_access_for_member", []string{"groups.add_user", "groups.update_user", "groups.memberships", "groups.remove_user"}, func(t *testing.T) {
		var g struct{ Data struct{ ID string } }
		mustCall(t, ctx, c, "groups.create", params{"name": "SDK member access " + member.ID}, &g)
		groupID := g.Data.ID
		if groupID == "" {
			t.Fatal("missing new group ID")
		}
		ref := params{"id": groupID, "userId": member.ID}
		mustCall(t, ctx, c, "groups.add_user", ref, nil)
		checkMemberPermission(t, ctx, c, "groups.memberships", groupID, "groupMemberships", "userId", member.ID, "member")
		mustCall(t, ctx, c, "groups.update_user", params{"id": groupID, "userId": member.ID, "permission": "admin"}, nil)
		checkMemberPermission(t, ctx, c, "groups.memberships", groupID, "groupMemberships", "userId", member.ID, "admin")
		mustCall(t, ctx, c, "groups.remove_user", ref, nil)
		checkMemberPermission(t, ctx, c, "groups.memberships", groupID, "groupMemberships", "userId", member.ID, "")
	})
	r.check(t, "direct_document_access", []string{"documents.add_user", "documents.remove_user", "documents.memberships"}, func(t *testing.T) {
		mustCall(t, ctx, c, "documents.add_user", params{"id": docID, "userId": member.ID, "permission": "read"}, nil)
		checkMemberPermission(t, ctx, c, "documents.memberships", docID, "memberships", "userId", member.ID, "read")
		mustCall(t, ctx, c, "documents.remove_user", params{"id": docID, "userId": member.ID}, nil)
		checkMemberPermission(t, ctx, c, "documents.memberships", docID, "memberships", "userId", member.ID, "")
	})
	r.check(t, "direct_collection_access", []string{"collections.add_user", "collections.remove_user", "collections.memberships"}, func(t *testing.T) {
		mustCall(t, ctx, c, "collections.add_user", params{"id": collID, "userId": member.ID, "permission": "read_write"}, nil)
		checkMemberPermission(t, ctx, c, "collections.memberships", collID, "memberships", "userId", member.ID, "read_write")
		mustCall(t, ctx, c, "collections.remove_user", params{"id": collID, "userId": member.ID}, nil)
		checkMemberPermission(t, ctx, c, "collections.memberships", collID, "memberships", "userId", member.ID, "")
	})
	r.check(t, "document_group_access", []string{"documents.add_group", "documents.remove_group", "documents.group_memberships"}, func(t *testing.T) {
		var group struct{ Data struct{ ID string } }
		mustCall(t, ctx, c, "groups.create", params{"name": "SDK direct document group " + member.ID}, &group)
		if group.Data.ID == "" {
			t.Fatal("missing group ID")
		}
		mustCall(t, ctx, c, "documents.add_group", params{"id": docID, "groupId": group.Data.ID, "permission": "read"}, nil)
		checkMemberPermission(t, ctx, c, "documents.group_memberships", docID, "groupMemberships", "groupId", group.Data.ID, "read")
		mustCall(t, ctx, c, "documents.remove_group", params{"id": docID, "groupId": group.Data.ID}, nil)
		checkMemberPermission(t, ctx, c, "documents.group_memberships", docID, "groupMemberships", "groupId", group.Data.ID, "")
	})
	r.check(t, "member_profile_role_and_suspension", []string{"users.update", "users.update_role", "users.suspend", "users.activate"}, func(t *testing.T) {
		id := params{"id": member.ID}
		userData(t, ctx, c, "users.update", params{"id": member.ID, "name": "Renamed fixture member"})
		if userData(t, ctx, c, "users.info", id).Name != "Renamed fixture member" {
			t.Fatal("member rename did not persist")
		}
		userData(t, ctx, c, "users.update_role", params{"id": member.ID, "role": "viewer"})
		if userData(t, ctx, c, "users.info", id).Role != "viewer" {
			t.Fatal("new role did not persist")
		}
		userData(t, ctx, c, "users.suspend", id)
		if !userData(t, ctx, c, "users.info", id).IsSuspended {
			t.Fatal("suspension did not persist")
		}
		userData(t, ctx, c, "users.activate", id)
		if userData(t, ctx, c, "users.info", id).IsSuspended {
			t.Fatal("reactivation did not persist")
		}
	})
	r.check(t, "remove_fixture_member", []string{"users.delete"}, func(t *testing.T) {
		ref := params{"id": member.ID}
		mustCall(t, ctx, c, "users.delete", ref, nil)
		var result struct{ Data fixtureUser }
		err := c.Raw().Call(ctx, "users.info", ref, &result)
		if !(errors.Is(err, raw.ErrNotFound) || errors.Is(err, raw.ErrForbidden)) {
			t.Fatalf("expected removed identity to be inaccessible, got %v", err)
		}
	})
}

func checkMemberPermission(t *testing.T, ctx context.Context, c *outline.Client, op, scope, field, key, target, expected string) {
	t.Helper()
	var reply struct {
		Data map[string][]map[string]json.RawMessage
	}
	mustCall(t, ctx, c, op, params{"id": scope, "limit": 50}, &reply)
	entries, ok := reply.Data[field]
	if !ok {
		t.Fatalf("missing membership field %s", field)
	}
	for _, e := range entries {
		var id, permission string
		_ = json.Unmarshal(e[key], &id)
		if id == target {
			_ = json.Unmarshal(e["permission"], &permission)
			if expected == "" || permission != expected {
				t.Fatalf("unexpected persisted permission %q for %s", permission, op)
			}
			return
		}
	}
	if expected != "" {
		t.Fatalf("missing membership in %s", op)
	}
}
