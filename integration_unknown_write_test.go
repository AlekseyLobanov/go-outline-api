package outline_test

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	outline "github.com/AlekseyLobanov/go-outline-api"
)

type lostIntegrationResponse struct {
	base     *integrationDoer
	attempts atomic.Int32
}

func (d *lostIntegrationResponse) Do(req *http.Request) (*http.Response, error) {
	resp, err := d.base.Do(req)
	if strings.HasSuffix(req.URL.Path, "/documents.update") {
		d.attempts.Add(1)
		if err != nil {
			return resp, err
		}
		resp.Body.Close()
		return nil, errors.New("test lost write response after real server reply")
	}
	return resp, err
}

func checkUnknownWriteResult(t *testing.T, ctx context.Context, c *outline.Client, r *report, collID string) {
	r.check(t, "unknown_write_result", []string{"documents.create", "documents.update", "documents.info"}, func(t *testing.T) {
		for _, mode := range []string{"replace", "append", "prepend", "patch"} {
			t.Run(mode, func(t *testing.T) {
				doc, err := c.Documents.Create(ctx, outline.CreateDocument{Title: "SDK ambiguous write " + mode, Markdown: "Original", CollectionID: collID})
				if err != nil {
					t.Fatal("create ambiguous write fixture")
				}
				lost := &lostIntegrationResponse{base: r.fixtures}
				writer, err := outline.New(os.Getenv("OUTLINE_URL"), outline.WithToken(os.Getenv("OUTLINE_TOKEN")), outline.WithHTTPClient(lost))
				if err != nil {
					t.Fatal("initialize controlled write client")
				}
				switch mode {
				case "replace":
					_, err = writer.Documents.ReplaceMarkdown(ctx, doc.ID, "Changed", outline.IfRevision(doc.Revision))
				case "append":
					_, err = writer.Documents.AppendMarkdown(ctx, doc.ID, "\n\nChanged", outline.IfRevision(doc.Revision))
				case "prepend":
					_, err = writer.Documents.PrependMarkdown(ctx, doc.ID, "Changed\n\n", outline.IfRevision(doc.Revision))
				case "patch":
					_, err = writer.Documents.PatchMarkdown(ctx, doc.ID, "Original", "Changed", outline.IfRevision(doc.Revision))
				}
				if err == nil || lost.attempts.Load() != 1 {
					t.Fatal("lost response did not return one failed attempt")
				}
				after, err := c.Documents.Get(ctx, doc.ID)
				if err != nil || after.Revision <= doc.Revision || !strings.Contains(after.Markdown, "Changed") {
					t.Fatal("real server write did not persist behind lost response")
				}
			})
		}
	})
}
