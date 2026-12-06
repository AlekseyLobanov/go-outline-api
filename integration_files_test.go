package outline_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"regexp"
	"strings"
	"testing"
	"time"

	outline "github.com/AlekseyLobanov/go-outline-api"
	"github.com/AlekseyLobanov/go-outline-api/raw"
)

// Each scenario targets objects created in the disposable workspace. The
// generated methods perform the request and decode it before these checks.
type rpcFixture struct {
	t   *testing.T
	ctx context.Context
	rpc *raw.Client
}

func (f rpcFixture) call(op string, in params) json.RawMessage {
	f.t.Helper()
	return namedEnvelope(f.t, f.ctx, f.rpc, op, in)
}

type objectEvidence struct {
	ID         string
	Title      string
	Index      string
	Event      string
	Data       json.RawMessage
	DocumentID string
	ResolvedAt *string
	Published  *bool
}

func (f rpcFixture) object(op string, in params) objectEvidence {
	f.t.Helper()
	var result objectEvidence
	data := f.call(op, in)
	if err := json.Unmarshal(data, &result); err != nil || result.ID == "" {
		f.t.Fatalf("%s returned an object without an id: %v", op, err)
	}
	return result
}

func assertListed(t *testing.T, data json.RawMessage, field, id string, expected bool) {
	t.Helper()
	if field != "" {
		var envelope map[string]json.RawMessage
		if err := json.Unmarshal(data, &envelope); err != nil {
			t.Fatal(err)
		}
		data = envelope[field]
	}
	var items []struct{ ID string }
	if err := json.Unmarshal(data, &items); err != nil || items == nil {
		t.Fatalf("expected an array of objects: %v", err)
	}
	for _, item := range items {
		if item.ID == id {
			if !expected {
				t.Fatal("removed or unpublished fixture still listed")
			}
			return
		}
	}
	if expected {
		t.Fatal("created fixture absent from list")
	}
}

func checkExtra(t *testing.T, ctx context.Context, c *outline.Client, r *report, collID, docID string) {
	t.Helper()
	checkAdditional(t, ctx, c, r, collID, docID)
	r.check(t, "collection_export_markdown_zip", []string{"collections.export", "fileOperations.info", "fileOperations.list", "fileOperations.redirect", "fileOperations.delete"}, func(t *testing.T) { checkExportZIP(t, ctx, c, collID) })
	r.check(t, "comment_lifecycle", []string{"comments.create", "comments.info", "comments.list", "comments.update", "comments.resolve", "comments.unresolve", "comments.add_reaction", "comments.remove_reaction", "reactions.list", "comments.delete"}, func(t *testing.T) {
		f := rpcFixture{t, ctx, c.Raw()}
		const oldText = "Original fixture comment"
		id := f.object("comments.create", params{"documentId": docID, "text": oldText}).ID
		byID := params{"id": id}
		comment := f.object("comments.info", byID)
		if comment.DocumentID != docID || !bytes.Contains(comment.Data, []byte(oldText)) {
			t.Fatal("comment has wrong document or content")
		}
		found := f.call("comments.list", params{"documentId": docID})
		assertListed(t, found, "", id, true)
		const newText = "Changed fixture comment"
		updated := f.object("comments.update", params{"id": id, "text": newText})
		if !bytes.Contains(updated.Data, []byte(newText)) {
			t.Fatal("updated comment missing changed text")
		}
		if f.object("comments.resolve", byID).ResolvedAt == nil {
			t.Fatal("missing resolution timestamp")
		}
		if f.object("comments.unresolve", byID).ResolvedAt != nil {
			t.Fatal("resolution timestamp remains")
		}
		reaction := params{"id": id, "emoji": "😄"}
		f.call("comments.add_reaction", reaction)
		list := func() []struct{ Emoji string } {
			var result []struct{ Emoji string }
			if err := json.Unmarshal(f.call("reactions.list", params{"commentId": id}), &result); err != nil {
				t.Fatal(err)
			}
			return result
		}
		if result := list(); len(result) != 1 || result[0].Emoji != "😄" {
			t.Fatal("created reaction absent")
		}
		f.call("comments.remove_reaction", reaction)
		if len(list()) != 0 {
			t.Fatal("deleted reaction still listed")
		}
		f.call("comments.delete", byID)
		assertListed(t, f.call("comments.list", params{"documentId": docID}), "", id, false)
	})
	r.check(t, "star_lifecycle", []string{"stars.create", "stars.list", "stars.update", "stars.delete"}, func(t *testing.T) {
		f := rpcFixture{t, ctx, c.Raw()}
		id := f.object("stars.create", params{"documentId": docID}).ID
		updated := f.object("stars.update", params{"id": id, "index": "a1"})
		if updated.ID != id || updated.Index != "a1" || updated.DocumentID != docID {
			t.Fatal("star update did not round-trip")
		}
		assertListed(t, f.call("stars.list", params{}), "stars", id, true)
		f.call("stars.delete", params{"id": id})
		assertListed(t, f.call("stars.list", params{}), "stars", id, false)
	})
	r.check(t, "pin_lifecycle", []string{"pins.create", "pins.info", "pins.list", "pins.update", "pins.delete"}, func(t *testing.T) {
		f := rpcFixture{t, ctx, c.Raw()}
		target := params{"collectionId": collID, "documentId": docID}
		id := f.object("pins.create", target).ID
		if f.object("pins.info", target).ID != id {
			t.Fatal("pin lookup resolved incorrect object")
		}
		if updated := f.object("pins.update", params{"id": id, "index": "a1"}); updated.Index != "a1" || updated.DocumentID != docID {
			t.Fatal("pin update did not round-trip")
		}
		list := func() json.RawMessage { return f.call("pins.list", params{"collectionId": collID}) }
		assertListed(t, list(), "pins", id, true)
		f.call("pins.delete", params{"id": id})
		assertListed(t, list(), "pins", id, false)
	})
	r.check(t, "subscription_lifecycle", []string{"subscriptions.create", "subscriptions.list", "subscriptions.info", "subscriptions.delete"}, func(t *testing.T) {
		f := rpcFixture{t, ctx, c.Raw()}
		target := params{"documentId": docID, "event": "documents.update"}
		created, err := f.rpc.SubscriptionsCreate(ctx, raw.SubscriptionsCreateRequest{DocumentId: &docID, Event: raw.SubscriptionEventDocumentsUpdate})
		if err != nil || created.Body.Data == nil || created.Body.Data.Id == nil {
			t.Fatalf("create typed subscription: %v", err)
		}
		id := *created.Body.Data.Id
		got := f.object("subscriptions.info", target)
		if got.ID != id || got.Event != "documents.update" {
			t.Fatal("subscription event/identity changed")
		}
		assertListed(t, f.call("subscriptions.list", target), "", id, true)
		f.call("subscriptions.delete", params{"id": id})
		// The absent subscription uses an empty 204 response.
		resp, err := f.rpc.SubscriptionsInfo(ctx, raw.SubscriptionsInfoRequest{DocumentId: &docID, Event: raw.SubscriptionEventDocumentsUpdate})
		if err != nil || resp.StatusCode != 204 {
			t.Fatalf("deleted subscription lookup: %v", err)
		}
	})
	r.check(t, "template_lifecycle", []string{"templates.create", "templates.info", "templates.list", "templates.update", "templates.duplicate", "templates.delete", "templates.restore"}, func(t *testing.T) {
		f := rpcFixture{t, ctx, c.Raw()}
		const initial = "SDK template fixture"
		templateBody := raw.ProseMirrorNode{Type: "doc", Content: []raw.ProseMirrorNode{{Type: "paragraph", Content: []raw.ProseMirrorNode{{Type: "text", Text: "Template body"}}}}}
		title, publish := initial, true
		created, err := f.rpc.TemplatesCreate(ctx, raw.TemplatesCreateRequest{CollectionId: &collID, Title: &title, Publish: &publish, Data: &templateBody})
		if err != nil || created.Body.Data == nil || created.Body.Data.Id == nil {
			t.Fatalf("create published typed template: %v", err)
		}
		id := *created.Body.Data.Id
		byID := params{"id": id}
		if f.object("templates.info", byID).Title != initial {
			t.Fatal("template title changed")
		}
		const updated = "SDK edited template fixture"
		if got := f.object("templates.update", params{"id": id, "title": updated}); got.Title != updated {
			t.Fatal("template edit did not persist")
		}
		assertListed(t, f.call("templates.list", params{"collectionId": collID}), "", id, true)
		duplicate := f.object("templates.duplicate", params{"id": id, "title": "SDK copy"})
		if duplicate.ID == id || duplicate.Title != "SDK copy" {
			t.Fatal("incorrect template copy")
		}
		f.call("templates.delete", params{"id": duplicate.ID})
		f.call("templates.delete", byID)
		if restored := f.object("templates.restore", byID); restored.ID != id || restored.Title != updated {
			t.Fatal("template restoration lost identity or changes")
		}
		f.call("templates.delete", byID)
	})
	r.check(t, "share_lifecycle", []string{"shares.create", "shares.info", "shares.update", "shares.list", "shares.revoke"}, func(t *testing.T) {
		f := rpcFixture{t, ctx, c.Raw()}
		target := params{"documentId": docID}
		id := f.object("shares.create", target).ID
		assertListed(t, f.call("shares.info", target), "shares", id, true)
		// Exercise public sharing inside this isolated test workspace only.
		got := f.object("shares.update", params{"id": id, "published": true})
		if got.Published == nil || !*got.Published {
			t.Fatal("share remained unpublished")
		}
		assertListed(t, f.call("shares.list", params{}), "", id, true)
		f.call("shares.revoke", params{"id": id})
		assertListed(t, f.call("shares.list", params{}), "", id, false)
	})
}

// checkExportZIP validates the asynchronous task, its signed result, and the
// bytes inside the archive. It uses a new attachment linked by a fresh document.
func checkExportZIP(t *testing.T, ctx context.Context, c *outline.Client, collectionID string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, 75*time.Second)
	defer cancel()
	doc, err := c.Documents.Create(ctx, outline.CreateDocument{Title: "SDK export with attachment", CollectionID: collectionID, Publish: true})
	if err != nil {
		t.Fatal(err)
	}
	const content = "outline SDK ZIP fixture payload\n"
	attachment, err := c.Attachments.Upload(ctx, outline.UploadOptions{Name: "sdk-asset.txt", Size: int64(len(content)), ContentType: "text/plain", DocumentID: doc.ID}, strings.NewReader(content))
	if err != nil || attachment.URL == "" {
		t.Fatalf("create attachment for archive: %v", err)
	}
	const marker = "Markdown with a linked ZIP fixture."
	link := "[Download](" + attachment.URL + ")"
	inline, err := c.Documents.ReplaceMarkdown(ctx, doc.ID, marker+" "+link, outline.IfRevision(doc.Revision))
	if err != nil {
		t.Fatal(err)
	}
	var portable struct{ Data string }
	mustCall(t, ctx, c, "documents.export", params{"id": doc.ID}, &portable)
	// Pin the observed v1.13.0 parser limitation: a native attachment link
	// consumes the preceding text when placed in the same paragraph.
	if strings.Contains(inline.Markdown, marker) || strings.Contains(portable.Data, marker) {
		t.Fatal("attachment parsing changed; recheck and update the documented server limitation")
	}
	written, err := c.Documents.ReplaceMarkdown(ctx, doc.ID, marker+"\n\n"+link, outline.IfRevision(inline.Revision))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(written.Markdown, marker) || !strings.Contains(written.Markdown, attachment.URL) {
		t.Fatal("written Markdown is missing the paragraph or attachment URL")
	}
	format := raw.CollectionsExportRequestFormatOutlineMarkdown
	includeFiles := true
	start, err := c.Raw().CollectionsExport(ctx, raw.CollectionsExportRequest{Id: collectionID, Format: &format, IncludeAttachments: &includeFiles})
	if err != nil || start.Body.Data == nil || start.Body.Data.FileOperation == nil || start.Body.Data.FileOperation.Id == nil {
		t.Fatalf("create collection export: %v", err)
	}
	id := *start.Body.Data.FileOperation.Id
	data := downloadExport(t, ctx, c, id)
	z, err := zip.OpenReader(data)
	if err != nil {
		t.Fatalf("invalid ZIP: %v", err)
	}
	defer z.Close()
	var targetEntry string
	exact := map[string]bool{}
	for _, entry := range z.File {
		if entry.FileInfo().IsDir() {
			continue
		}
		src, err := entry.Open()
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(io.LimitReader(src, (1<<20)+1))
		src.Close()
		if err != nil || len(body) > 1<<20 {
			t.Fatal("ZIP entry exceeds explicit 1 MiB test limit or could not be read")
		}
		exact[entry.Name] = string(body) == content
		if strings.HasSuffix(entry.Name, ".md") && bytes.Contains(body, []byte(marker)) {
			for _, match := range regexp.MustCompile(`\[[^]]*\]\(([^)]+)\)`).FindAllSubmatch(body, -1) {
				target, err := url.Parse(string(match[1]))
				if err != nil || target.Scheme != "" || target.Host != "" || strings.HasPrefix(target.Path, "/") {
					continue
				}
				targetEntry = path.Clean(path.Join(path.Dir(entry.Name), target.Path))
				break
			}
		}
	}
	if targetEntry == "" || !exact[targetEntry] {
		t.Fatal("Markdown link in export must resolve to the ZIP entry containing the exact uploaded bytes")
	}
	removed, err := c.Raw().FileOperationsDelete(ctx, raw.FileOperationsDeleteRequest{Id: id})
	if err != nil || removed.Body.Success == nil || !*removed.Body.Success {
		t.Fatalf("delete export job: %v", err)
	}
	f := rpcFixture{t, ctx, c.Raw()}
	assertListed(t, f.call("fileOperations.list", params{"type": "export"}), "", id, false)
}

// downloadExport waits for a real background export and downloads its signed
// result without Outline credentials. Only the test fixture's storage is used.
func downloadExport(t *testing.T, ctx context.Context, c *outline.Client, id string) string {
	t.Helper()
	for {
		info, err := c.Raw().FileOperationsInfo(ctx, raw.FileOperationsInfoRequest{Id: id})
		if err != nil || info.Body.Data == nil || info.Body.Data.State == nil || info.Body.Data.Id == nil || *info.Body.Data.Id != id {
			t.Fatalf("read export job: %v", err)
		}
		switch *info.Body.Data.State {
		case raw.FileOperationStateComplete:
		case raw.FileOperationStateCreating, raw.FileOperationStateUploading:
			select {
			case <-ctx.Done():
				t.Fatal("collection export did not finish before deadline")
			case <-time.After(500 * time.Millisecond):
			}
			continue
		default:
			t.Fatalf("unexpected export job state %q", *info.Body.Data.State)
		}
		break
	}
	redirect, err := c.Raw().FileOperationsRedirect(ctx, raw.FileOperationsRedirectRequest{Id: id})
	if err != nil {
		t.Fatal(err)
	}
	dest, locationErr := redirect.Location()
	redirect.Body.Close()
	if redirect.StatusCode != http.StatusFound || locationErr != nil || dest == nil || redirect.Request == nil || dest.User != nil {
		t.Fatal("expected a signed export redirect")
	}
	expected := redirect.Request.URL.Scheme + "://" + redirect.Request.URL.Host
	if configured := os.Getenv("OUTLINE_TEST_STORAGE_ORIGIN"); configured != "" {
		expected = strings.TrimSuffix(configured, "/")
	}
	if dest.Scheme+"://"+dest.Host != expected {
		t.Fatal("export redirect disagrees with fixture storage origin")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, dest.String(), nil)
	if err != nil {
		t.Fatal("invalid signed export URL")
	}
	storage := &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := storage.Do(req)
	if err != nil {
		t.Fatal("failed to fetch signed archive")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("signed archive download: HTTP %d", res.StatusCode)
	}
	if !strings.Contains(res.Header.Get("Content-Type"), "zip") {
		t.Fatal("export download is not ZIP")
	}
	target, err := os.CreateTemp(t.TempDir(), "export-*.zip")
	if err != nil {
		t.Fatal("cannot create archive fixture file")
	}
	n, copyErr := io.Copy(target, io.LimitReader(res.Body, (8<<20)+1))
	closeErr := target.Close()
	if copyErr != nil || closeErr != nil {
		t.Fatal("failed to save signed archive")
	}
	if n > 8<<20 {
		t.Fatal("archive exceeds explicit 8 MiB test limit")
	}
	return target.Name()
}
