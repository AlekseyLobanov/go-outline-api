package outline

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/AlekseyLobanov/go-outline-api/raw"
)

// AttachmentsService transfers files using the upload mode and URLs provided
// by the target Outline instance. Storage requests never carry the API token.
type AttachmentsService struct {
	rpc     *raw.Client
	base    *url.URL
	storage HTTPDoer
}

// UploadOptions describes an upload. Size is the exact number of source bytes.
// An absent ContentType uses application/octet-stream.
type UploadOptions struct {
	Name        string `json:"name"`
	ContentType string `json:"contentType"`
	Size        int64  `json:"size"`
	DocumentID  string `json:"documentId,omitempty"`
}

// Attachment identifies the created object. URL is the Outline redirect URL.
type Attachment struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	ContentType string `json:"contentType"`
	URL         string `json:"url"`
	DocumentID  string `json:"documentId"`
}

// StorageError contains the status of a failed signed upload or download.
// Signed URL query strings are intentionally absent from its message.
type StorageError struct {
	Method     string
	StatusCode int
}

func (e *StorageError) Error() string {
	return fmt.Sprintf("outline: storage %s returned HTTP %d", e.Method, e.StatusCode)
}

func storageClient(doer HTTPDoer) HTTPDoer {
	if client, ok := doer.(*http.Client); ok && client != nil {
		clone := *client
		clone.Jar = nil
		clone.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		return &clone
	}
	return doer
}

func storageURL(base *url.URL, location string) (*url.URL, error) {
	if location == "" {
		return nil, errors.New("outline: missing storage URL")
	}
	dest, err := base.Parse(location)
	if err != nil || dest.Host == "" || dest.User != nil || dest.Fragment != "" || (dest.Scheme != "http" && dest.Scheme != "https") {
		return nil, errors.New("outline: invalid storage URL")
	}
	if base.Scheme == "https" && dest.Scheme != "https" {
		return nil, errors.New("outline: storage URL downgrades HTTPS to HTTP")
	}
	return dest, nil
}

func (s AttachmentsService) transfer(req *http.Request) (*http.Response, error) {
	resp, err := s.storage.Do(req)
	if err != nil {
		if resp != nil && resp.Body != nil {
			resp.Body.Close()
		}
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err
		}
		return nil, fmt.Errorf("outline: storage %s: %w", req.Method, err)
	}
	if resp == nil || resp.Body == nil {
		return nil, errors.New("outline: storage transport returned an incomplete response")
	}
	return resp, nil
}

// Download streams the attachment into dst. The caller owns dst. The SDK
// obtains the location using the Outline token and follows storage redirects
// separately using the unauthenticated storage client.
func (s AttachmentsService) Download(ctx context.Context, id string, dst io.Writer) error {
	if dst == nil {
		return errors.New("outline: nil attachment destination")
	}
	data, err := json.Marshal(idRequest{ID: id})
	if err != nil {
		return err
	}
	resp, err := s.rpc.Do(ctx, "attachments.redirect", bytes.NewReader(data), "application/json", "*/*")
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 400 {
		return raw.DecodeError("attachments.redirect", resp)
	}
	origin := s.base
	if resp.Request != nil && resp.Request.URL != nil {
		origin = resp.Request.URL
	}
	for redirects := 0; resp.StatusCode >= 300 && resp.StatusCode < 400; redirects++ {
		location := resp.Header.Get("Location")
		resp.Body.Close()
		if redirects >= 10 {
			return errors.New("outline: too many storage redirects")
		}
		target, err := storageURL(origin, location)
		if err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
		if err != nil {
			return err
		}
		resp, err = s.transfer(req)
		if err != nil {
			return err
		}
		origin = target
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &StorageError{Method: http.MethodGet, StatusCode: resp.StatusCode}
	}
	_, err = io.Copy(dst, resp.Body)
	return err
}

type uploadTicket struct {
	Mode       string            `json:"mode"`
	URL        string            `json:"url"`
	UploadURL  string            `json:"uploadUrl"`
	Headers    map[string]string `json:"headers"`
	Form       map[string]string `json:"form"`
	Attachment *Attachment       `json:"attachment"`
}

// Upload registers the object with Outline then streams src to storage. If the
// second phase fails it returns the registered attachment together with the
// error so the caller can reconcile it. It does not close src or retry uploads.
func (s AttachmentsService) Upload(ctx context.Context, meta UploadOptions, src io.Reader) (*Attachment, error) {
	if src == nil || meta.Size < 0 || meta.Name == "" || strings.ContainsAny(meta.Name, "\r\n\x00") {
		return nil, errors.New("outline: an upload requires a reader, a valid filename and a nonnegative size")
	}
	if meta.ContentType == "" {
		meta.ContentType = "application/octet-stream"
	}
	ticket, err := dataCall[uploadTicket](ctx, s.rpc, "attachments.create", meta)
	if err != nil {
		return nil, err
	}
	if ticket.Attachment == nil || ticket.Attachment.ID == "" {
		return nil, errors.New("outline: missing registered attachment")
	}
	req, err := s.uploadRequest(ctx, meta, src, ticket)
	if err != nil {
		return ticket.Attachment, err
	}
	resp, err := s.transfer(req)
	if err != nil {
		return ticket.Attachment, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ticket.Attachment, &StorageError{Method: req.Method, StatusCode: resp.StatusCode}
	}
	return ticket.Attachment, nil
}

func (s AttachmentsService) uploadRequest(ctx context.Context, meta UploadOptions, src io.Reader, ticket *uploadTicket) (*http.Request, error) {
	var method, location, contentType string
	var length int64
	var body io.Reader
	switch ticket.Mode {
	case "put":
		method, location, contentType, length = http.MethodPut, ticket.URL, meta.ContentType, meta.Size
		// Only expose the caller's Read method. net/http owns its request body.
		body = struct{ io.Reader }{src}
		if length == 0 {
			body = http.NoBody
		}
	case "post":
		method, location = http.MethodPost, ticket.UploadURL
		var err error
		body, contentType, length, err = multipartUpload(meta, src, ticket.Form)
		if err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("outline: unsupported upload mode %q", ticket.Mode)
	}
	target, err := storageURL(s.base, location)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, target.String(), body)
	if err != nil {
		return nil, err
	}
	req.ContentLength = length
	req.Header.Set("Content-Type", contentType)
	if method == http.MethodPut {
		for key, value := range ticket.Headers {
			switch strings.ToLower(key) {
			case "content-length":
				signed, err := strconv.ParseInt(value, 10, 64)
				if err != nil || signed != length {
					return nil, errors.New("outline: signed upload size disagrees with declared size")
				}
			case "authorization", "proxy-authorization", "cookie", "host":
				return nil, errors.New("outline: unexpected credential or host header in signed upload")
			default:
				req.Header.Set(key, value)
			}
		}
	}
	return req, nil
}

// Only form fields and MIME boundaries are buffered. This approach streams
// large uploads without a background goroutine and sets a known content length.
func multipartUpload(meta UploadOptions, src io.Reader, fields map[string]string) (io.Reader, string, int64, error) {
	var framing bytes.Buffer
	w := multipart.NewWriter(&framing)
	for key, value := range fields {
		if strings.ContainsAny(key, "\r\n\x00") {
			return nil, "", 0, errors.New("outline: invalid multipart form field name")
		}
		if err := w.WriteField(key, value); err != nil {
			return nil, "", 0, err
		}
	}
	if _, err := w.CreateFormFile("file", meta.Name); err != nil {
		return nil, "", 0, err
	}
	prefixLength := framing.Len()
	if err := w.Close(); err != nil {
		return nil, "", 0, err
	}
	encoded := framing.Bytes()
	length := meta.Size + int64(len(encoded))
	if length < meta.Size {
		return nil, "", 0, errors.New("outline: multipart body is too large")
	}
	return io.MultiReader(bytes.NewReader(encoded[:prefixLength]), src, bytes.NewReader(encoded[prefixLength:])), w.FormDataContentType(), length, nil
}
