package raw

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"path/filepath"
	"strconv"
	"strings"
)

// ProseMirrorNode is an editor node in a template's rich-text document.
// Set Type to "doc" at the root. A published template needs content.
type ProseMirrorNode struct {
	Type    string            `json:"type"`
	Text    string            `json:"text,omitempty"`
	Attrs   map[string]any    `json:"attrs,omitempty"`
	Marks   []ProseMirrorMark `json:"marks,omitempty"`
	Content []ProseMirrorNode `json:"content,omitempty"`
}

// ProseMirrorMark attaches formatting or a link to a rich-text node.
type ProseMirrorMark struct {
	Type  string         `json:"type"`
	Attrs map[string]any `json:"attrs,omitempty"`
}

// DocumentsImportRequest is a multipart document import. The caller owns File.
type DocumentsImportRequest struct {
	File             io.Reader
	Filename         string
	ContentType      string
	CollectionID     string
	ParentDocumentID string
	Publish          *bool
}

// DocumentsImport streams a multipart file without reading it into memory.
func (c *Client) DocumentsImport(ctx context.Context, in DocumentsImportRequest) (*Response[DocumentsImportResult], error) {
	if in.File == nil || in.Filename == "" || strings.ContainsAny(in.Filename, "\r\n") {
		return nil, errors.New("outline: multipart import requires a file and a valid filename")
	}
	var frame bytes.Buffer
	writer := multipart.NewWriter(&frame)
	for _, field := range []struct{ name, value string }{{"collectionId", in.CollectionID}, {"parentDocumentId", in.ParentDocumentID}} {
		if field.value != "" {
			if err := writer.WriteField(field.name, field.value); err != nil {
				return nil, err
			}
		}
	}
	if in.Publish != nil {
		if err := writer.WriteField("publish", strconv.FormatBool(*in.Publish)); err != nil {
			return nil, err
		}
	}
	contentType := in.ContentType
	if contentType == "" {
		contentType = mime.TypeByExtension(filepath.Ext(in.Filename))
	}
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	if _, _, err := mime.ParseMediaType(contentType); err != nil || strings.ContainsAny(contentType, "\r\n") {
		return nil, errors.New("outline: invalid import content type")
	}
	headers := make(textproto.MIMEHeader)
	headers.Set("Content-Disposition", mime.FormatMediaType("form-data", map[string]string{"name": "file", "filename": in.Filename}))
	headers.Set("Content-Type", contentType)
	if _, err := writer.CreatePart(headers); err != nil {
		return nil, err
	}
	offset := frame.Len()
	if err := writer.Close(); err != nil {
		return nil, err
	}
	data := frame.Bytes()
	stream := io.MultiReader(bytes.NewReader(data[:offset]), in.File, bytes.NewReader(data[offset:]))
	var result DocumentsImportResult
	var capture bytes.Buffer
	resp, err := c.decode(ctx, "documents.import", stream, writer.FormDataContentType(), &result, &capture)
	if err != nil {
		return nil, err
	}
	return &Response[DocumentsImportResult]{StatusCode: resp.StatusCode, Header: resp.Header, Body: result, RawJSON: capture.Bytes()}, nil
}

// ImportAttachmentRequest imports a file already present in Outline storage.
type ImportAttachmentRequest struct {
	AttachmentID     string `json:"attachmentId"`
	CollectionID     string `json:"collectionId,omitempty"`
	ParentDocumentID string `json:"parentDocumentId,omitempty"`
	Publish          *bool  `json:"publish,omitempty"`
}

// DocumentsImportFromAttachment imports by ID without transferring file bytes.
func (c *Client) DocumentsImportFromAttachment(ctx context.Context, in ImportAttachmentRequest) (*Response[DocumentsImportResult], error) {
	return invoke[DocumentsImportResult](ctx, c, "documents.import", in)
}

func (c *Client) stream(ctx context.Context, op string, in any, accept string) (*http.Response, error) {
	buf, err := json.Marshal(in)
	if err != nil {
		return nil, fmt.Errorf("outline %s: encode request: %w", op, err)
	}
	resp, err := c.Do(ctx, op, bytes.NewReader(buf), "application/json", accept)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 400 {
		return nil, DecodeError(op, resp)
	}
	return resp, nil
}

// DocumentsExportStream supports content negotiation. The server may return a
// ZIP for a document with attachments. Inspect Content-Type and close Body.
func (c *Client) DocumentsExportStream(ctx context.Context, in DocumentsExportRequest, accept string) (*http.Response, error) {
	return c.stream(ctx, "documents.export", in, accept)
}

// RevisionsExportStream returns an individual revision as a stream. Inspect
// Content-Type and close Body.
func (c *Client) RevisionsExportStream(ctx context.Context, in RevisionsExportRequest, accept string) (*http.Response, error) {
	return c.stream(ctx, "revisions.export", in, accept)
}

// StartDocumentsExport requests a nested export and decodes the returned job.
func (c *Client) StartDocumentsExport(ctx context.Context, in DocumentsExportRequest, accept string) (*FileOperation, error) {
	nested := true
	in.IncludeChildDocuments = &nested
	resp, err := c.DocumentsExportStream(ctx, in, accept)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var result struct {
		Data struct {
			FileOperation *FileOperation `json:"fileOperation"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("outline documents.export: decode job: %w", err)
	}
	if result.Data.FileOperation == nil {
		return nil, errors.New("outline documents.export: response omitted fileOperation")
	}
	return result.Data.FileOperation, nil
}
