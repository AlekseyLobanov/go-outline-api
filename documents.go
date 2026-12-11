package outline

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"time"

	"github.com/AlekseyLobanov/go-outline-api/raw"
)

// Document is the Markdown representation of an Outline document. The Markdown
// body excludes the title. Revision can be passed to IfRevision on a later edit.
type Document struct {
	ID               string     `json:"id"`
	URLID            string     `json:"urlId"`
	URL              string     `json:"url"`
	Title            string     `json:"title"`
	Markdown         string     `json:"text"`
	Revision         int        `json:"revision"`
	CollectionID     string     `json:"collectionId"`
	ParentDocumentID string     `json:"parentDocumentId"`
	PublishedAt      *time.Time `json:"publishedAt"`
}

// CreateDocument describes a draft or published Markdown document. The zero
// value of Publish creates a draft.
type CreateDocument struct {
	Title            string `json:"title"`
	Markdown         string `json:"text"`
	CollectionID     string `json:"collectionId,omitempty"`
	ParentDocumentID string `json:"parentDocumentId,omitempty"`
	Publish          bool   `json:"publish"`
}

// DocumentsService reads and writes Markdown documents.
type DocumentsService struct{ rpc *raw.Client }

// Get accepts either a document UUID or its urlId.
func (s DocumentsService) Get(ctx context.Context, id string) (*Document, error) {
	resp, err := s.rpc.DocumentsInfo(ctx, raw.DocumentsInfoRequest{Id: &id})
	if err != nil {
		return nil, err
	}
	return markdownDocument(resp.Body.Data)
}

// Create creates a draft or publishes directly when Publish is set.
func (s DocumentsService) Create(ctx context.Context, in CreateDocument) (*Document, error) {
	req := raw.DocumentsCreateRequest{Title: &in.Title, Text: &in.Markdown, Publish: &in.Publish}
	if in.CollectionID != "" {
		req.CollectionId.Set(in.CollectionID)
	}
	if in.ParentDocumentID != "" {
		req.ParentDocumentId.Set(in.ParentDocumentID)
	}
	resp, err := s.rpc.DocumentsCreate(ctx, req)
	if err != nil {
		return nil, err
	}
	return markdownDocument(resp.Body.Data)
}

type idRequest struct {
	ID string `json:"id"`
}

type updateOptions struct {
	expectedRevision *int
}

// UpdateOption configures a Markdown edit.
type UpdateOption func(*updateOptions)

// IfRevision rejects an edit if the document no longer has the supplied
// revision. Zero is a valid expected revision. A stale revision returns
// an error matching ErrConflict.
func IfRevision(revision int) UpdateOption {
	return func(u *updateOptions) { u.expectedRevision = &revision }
}

// ReplaceMarkdown replaces the complete body, including an intentionally empty
// string. Without IfRevision the write is unconditional.
func (s DocumentsService) ReplaceMarkdown(ctx context.Context, id, body string, opts ...UpdateOption) (*Document, error) {
	return s.updateMarkdown(ctx, raw.DocumentsUpdateRequest{Id: id, Text: &body}, false, opts...)
}

func (s DocumentsService) updateMarkdown(ctx context.Context, req raw.DocumentsUpdateRequest, requireRevision bool, opts ...UpdateOption) (*Document, error) {
	var in updateOptions
	for _, opt := range opts {
		if opt == nil {
			return nil, errors.New("outline: nil update option")
		}
		opt(&in)
	}
	if in.expectedRevision != nil && *in.expectedRevision < 0 {
		return nil, errors.New("outline: revision must be nonnegative")
	}
	if requireRevision && in.expectedRevision == nil {
		return nil, errors.New("outline: Markdown edit requires IfRevision")
	}
	req.LastRevision = in.expectedRevision
	resp, err := s.rpc.DocumentsUpdate(ctx, req)
	if err != nil {
		return nil, err
	}
	return markdownDocument(resp.Body.Data)
}

// A wrong API-version header changes the response shape. Fail explicitly
// instead of exposing an empty body or an invented revision for a later write.
func markdownDocument(d *raw.Document) (*Document, error) {
	if d == nil || d.Id == nil || d.Text == nil || d.Revision == nil {
		return nil, errors.New("outline: expected a Markdown document with id, text, and revision")
	}
	collectionID, _ := d.CollectionId.Get()
	parentID, _ := d.ParentDocumentId.Get()
	doc := Document{ID: *d.Id, URLID: stringValue(d.UrlId), URL: stringValue(d.Path), Title: stringValue(d.Title), Markdown: *d.Text, Revision: *d.Revision, CollectionID: collectionID, ParentDocumentID: parentID}
	if doc.URL == "" {
		doc.URL = stringValue(d.Url)
	}
	if at, err := d.PublishedAt.Get(); err == nil {
		doc.PublishedAt = &at
	}
	return &doc, nil
}

func stringValue(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// SearchOptions limits a full-text search. PageSize controls the iterator's
// batch size; SearchPage takes the size from its PageRequest.
type SearchOptions struct {
	Query        string
	CollectionID string
	PageSize     int
}

// SearchHit preserves the match snippet and relevance provided by Outline.
type SearchHit struct {
	Document Document `json:"document"`
	Context  string   `json:"context"`
	Ranking  float64  `json:"ranking"`
}

// SearchPage returns one page and the server-reported total, when available.
// Each hit has the same Markdown document guarantees as Get and ListPage.
// A response missing a document's id, text, or revision returns an error.
func (s DocumentsService) SearchPage(ctx context.Context, opts SearchOptions, req PageRequest) (*Page[SearchHit], error) {
	body := struct {
		Query        string `json:"query"`
		CollectionID string `json:"collectionId,omitempty"`
		PageRequest
	}{opts.Query, opts.CollectionID, req}
	type searchHit struct {
		Document *raw.Document `json:"document"`
		Context  string        `json:"context"`
		Ranking  float64       `json:"ranking"`
	}
	page, err := pageCall[searchHit](ctx, s.rpc, "documents.search", body, req)
	if err != nil {
		return nil, err
	}
	result := &Page[SearchHit]{Offset: page.Offset, Limit: page.Limit, Total: page.Total, Items: make([]SearchHit, 0, len(page.Items))}
	for i, item := range page.Items {
		doc, err := markdownDocument(item.Document)
		if err != nil {
			return nil, fmt.Errorf("outline: documents.search hit %d: %w", i, err)
		}
		result.Items = append(result.Items, SearchHit{Document: *doc, Context: item.Context, Ranking: item.Ranking})
	}
	return result, nil
}

// Search lazily iterates search hits. Breaking the range stops all further
// fetches. An error terminates the sequence after a single error result.
func (s DocumentsService) Search(ctx context.Context, opts SearchOptions) iter.Seq2[SearchHit, error] {
	return pages(ctx, opts.PageSize, func(req PageRequest) (*Page[SearchHit], error) { return s.SearchPage(ctx, opts, req) })
}

// AppendMarkdown appends Markdown using Outline's append mode. IfRevision is
// required; a conflict is returned without retrying or rebasing the change.
func (s DocumentsService) AppendMarkdown(ctx context.Context, id, body string, opts ...UpdateOption) (*Document, error) {
	mode := raw.TextEditModeAppend
	return s.updateMarkdown(ctx, raw.DocumentsUpdateRequest{Id: id, Text: &body, EditMode: &mode}, true, opts...)
}

// PrependMarkdown prepends Markdown using Outline's prepend mode. IfRevision
// is required. The server controls paragraph boundaries and normalization.
func (s DocumentsService) PrependMarkdown(ctx context.Context, id, body string, opts ...UpdateOption) (*Document, error) {
	mode := raw.TextEditModePrepend
	return s.updateMarkdown(ctx, raw.DocumentsUpdateRequest{Id: id, Text: &body, EditMode: &mode}, true, opts...)
}

// PatchMarkdown replaces findText using Outline's patch mode. IfRevision and
// nonempty findText are required. Empty body deletes the matching text.
// Matching and Markdown normalization are performed by the server.
func (s DocumentsService) PatchMarkdown(ctx context.Context, id, findText, body string, opts ...UpdateOption) (*Document, error) {
	if findText == "" {
		return nil, errors.New("outline: patch requires nonempty findText")
	}
	mode := raw.TextEditModePatch
	return s.updateMarkdown(ctx, raw.DocumentsUpdateRequest{Id: id, Text: &body, FindText: &findText, EditMode: &mode}, true, opts...)
}

// ListDocumentsOptions filters a document listing. PageSize controls the
// iterator's batch size; ListPage uses its PageRequest instead. Advanced
// filters and sorting are available through Raw().DocumentsList.
type ListDocumentsOptions struct {
	CollectionID     string
	ParentDocumentID string
	PageSize         int
}

// ListPage returns one page of Markdown documents visible to the caller.
func (s DocumentsService) ListPage(ctx context.Context, opts ListDocumentsOptions, req PageRequest) (*Page[Document], error) {
	body := struct {
		CollectionID     string `json:"collectionId,omitempty"`
		ParentDocumentID string `json:"parentDocumentId,omitempty"`
		PageRequest
	}{opts.CollectionID, opts.ParentDocumentID, req}
	page, err := pageCall[raw.Document](ctx, s.rpc, "documents.list", body, req)
	if err != nil {
		return nil, err
	}
	result := &Page[Document]{Offset: page.Offset, Limit: page.Limit, Total: page.Total, Items: make([]Document, 0, len(page.Items))}
	for _, item := range page.Items {
		doc, err := markdownDocument(&item)
		if err != nil {
			return nil, err
		}
		result.Items = append(result.Items, *doc)
	}
	return result, nil
}

// List lazily iterates documents with the same filters on every page.
// Offset pagination is not a snapshot of concurrently changing documents.
func (s DocumentsService) List(ctx context.Context, opts ListDocumentsOptions) iter.Seq2[Document, error] {
	return pages(ctx, opts.PageSize, func(req PageRequest) (*Page[Document], error) { return s.ListPage(ctx, opts, req) })
}
