package outline

import (
	"context"
	"errors"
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

// UpdateOption configures a Markdown replacement.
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
	resp, err := s.rpc.DocumentsUpdate(ctx, raw.DocumentsUpdateRequest{Id: id, Text: &body, LastRevision: in.expectedRevision})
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
func (s DocumentsService) SearchPage(ctx context.Context, opts SearchOptions, req PageRequest) (*Page[SearchHit], error) {
	body := struct {
		Query        string `json:"query"`
		CollectionID string `json:"collectionId,omitempty"`
		PageRequest
	}{opts.Query, opts.CollectionID, req}
	return pageCall[SearchHit](ctx, s.rpc, "documents.search", body, req)
}

// Search lazily iterates search hits. Breaking the range stops all further
// fetches. An error terminates the sequence after a single error result.
func (s DocumentsService) Search(ctx context.Context, opts SearchOptions) iter.Seq2[SearchHit, error] {
	return pages(ctx, opts.PageSize, func(req PageRequest) (*Page[SearchHit], error) { return s.SearchPage(ctx, opts, req) })
}
