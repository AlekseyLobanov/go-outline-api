package raw

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/oapi-codegen/nullable"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) Do(req *http.Request) (*http.Response, error) { return f(req) }

func response(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}

func newClient(t *testing.T, opts ...Option) *Client {
	t.Helper()
	c, err := New("https://example.test/outline/api/", opts...)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestRequestAndResponse(t *testing.T) {
	id := "outline-slug"
	rev := 12
	var events []RequestEvent
	c := newClient(t, WithToken("test-token"), WithObserver(func(_ context.Context, e RequestEvent) { events = append(events, e) }),
		WithHTTPClient(roundTrip(func(req *http.Request) (*http.Response, error) {
			if req.URL.String() != "https://example.test/outline/api/documents.update" || req.Method != "POST" || req.Header.Get("Authorization") != "Bearer test-token" || req.Header.Get("Accept") != "application/json" {
				t.Fatal(req)
			}
			var payload map[string]json.RawMessage
			if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
				t.Fatal(err)
			}
			if string(payload["lastRevision"]) != "12" || string(payload["color"]) != "null" || payload["text"] != nil {
				t.Fatalf("patch changed: %s", payload)
			}
			r := response(200, `{"ok":true,"data":{"id":"doc","revision":13,"text":"# text"}}`)
			r.Header.Set("X-Request-ID", "receipt")
			return r, nil
		})))
	r, err := c.DocumentsUpdate(t.Context(), DocumentsUpdateRequest{Id: id, LastRevision: &rev, Color: nullable.NewNullNullable[string]()})
	if err != nil || r.StatusCode != 200 || r.Header.Get("X-Request-ID") != "receipt" || *r.Body.Data.Revision != 13 {
		t.Fatalf("%+v: %v", r, err)
	}
	if len(events) != 1 || events[0].Operation != "documents.update" || events[0].StatusCode != 200 || events[0].Outcome != "success" {
		t.Fatal(events)
	}
}

func TestFailures(t *testing.T) {
	for _, s := range []string{"", "mailto:a@example.test", "https://u:p@example.test", "https://example.test?x=1", "https://example.test/#f"} {
		if _, err := New(s); err == nil {
			t.Fatal(s)
		}
	}
	if _, err := New("https://example.test", WithHTTPClient(nil)); err == nil {
		t.Fatal("nil doer")
	}
	if _, err := New("https://example.test", WithHTTPClient((*http.Client)(nil))); err == nil {
		t.Fatal("typed nil doer")
	}
	c := newClient(t)
	for _, op := range []string{"https://elsewhere/path", "../documents.info", "documents.info?token=X", "documents.info/a"} {
		if _, err := c.Do(t.Context(), op, nil, "", ""); err == nil {
			t.Fatal(op)
		}
	}
	for _, pair := range []struct {
		code     int
		sentinel error
	}{{401, ErrUnauthorized}, {403, ErrForbidden}, {404, ErrNotFound}, {409, ErrConflict}, {429, ErrRateLimited}, {503, nil}} {
		c := newClient(t, WithHTTPClient(roundTrip(func(*http.Request) (*http.Response, error) {
			r := response(pair.code, `{"error":"document_conflict","message":"changed"}`)
			r.Header.Set("Retry-After", "6")
			return r, nil
		})))
		_, err := c.DocumentsInfo(t.Context(), DocumentsInfoRequest{})
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.Code != "document_conflict" || apiErr.RetryAfter != 6*time.Second || !strings.Contains(err.Error(), "documents.info") {
			t.Fatal(err)
		}
		if pair.sentinel != nil && !errors.Is(err, pair.sentinel) {
			t.Fatal(err)
		}
	}
	c = newClient(t, WithHTTPClient(roundTrip(func(*http.Request) (*http.Response, error) { return nil, context.Canceled })))
	if err := c.Call(t.Context(), "documents.info", nil, nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := c.Call(t.Context(), "documents.info", make(chan int), nil); err == nil {
		t.Fatal("encoded channel")
	}
	c = newClient(t, WithHTTPClient(roundTrip(func(*http.Request) (*http.Response, error) { return response(200, "broken json"), nil })))
	if err := c.Call(t.Context(), "documents.info", nil, new(any)); err == nil {
		t.Fatal("decoded invalid JSON")
	}
	c = newClient(t, WithHTTPClient(roundTrip(func(*http.Request) (*http.Response, error) { return nil, nil })))
	if err := c.Call(t.Context(), "documents.info", nil, nil); err == nil {
		t.Fatal("missing response")
	}
}

func TestSingleHopRedirect(t *testing.T) {
	stop := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("followed redirect carrying API credentials") }))
	defer stop.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer proof" {
			t.Error("missing auth")
		}
		http.Redirect(w, r, stop.URL, http.StatusFound)
	}))
	defer server.Close()
	original := server.Client()
	c, err := New(server.URL, WithToken("proof"), WithHTTPClient(original))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := c.AttachmentsRedirect(t.Context(), AttachmentsRedirectRequest{Id: "id"})
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 302 || resp.Header.Get("Location") != stop.URL || original.CheckRedirect != nil {
		t.Fatal(resp.Status)
	}
}

func TestFormats(t *testing.T) {
	var calls int
	c := newClient(t, WithHTTPClient(roundTrip(func(req *http.Request) (*http.Response, error) {
		calls++
		if strings.HasSuffix(req.URL.Path, "documents.import") {
			m, err := req.MultipartReader()
			if err != nil {
				t.Fatal(err)
			}
			form, err := m.ReadForm(128 << 10)
			if err != nil {
				t.Fatal(err)
			}
			defer form.RemoveAll()
			file, err := form.File["file"][0].Open()
			if err != nil {
				t.Fatal(err)
			}
			defer file.Close()
			data, err := io.ReadAll(file)
			if err != nil || string(data) != "body" || form.Value["collectionId"][0] != "c" || form.Value["publish"][0] != "false" {
				t.Fatalf("form=%v, body=%s, err=%v", form.Value, data, err)
			}
			return response(200, `{"data":{"id":"doc"}}`), nil
		}
		if req.Header.Get("Accept") != "text/markdown" {
			t.Fatal(req.Header)
		}
		if calls == 2 {
			return response(200, `{"data":{"fileOperation":{"id":"job"}}}`), nil
		}
		return response(200, "markdown"), nil
	})))
	publish := false
	res, err := c.DocumentsImport(t.Context(), DocumentsImportRequest{File: strings.NewReader("body"), Filename: "doc.md", CollectionID: "c", Publish: &publish})
	if err != nil || *res.Body.Data.Id != "doc" {
		t.Fatal(res, err)
	}
	if _, err := c.DocumentsImport(t.Context(), DocumentsImportRequest{}); err == nil {
		t.Fatal("missing file")
	}
	job, err := c.StartDocumentsExport(t.Context(), DocumentsExportRequest{Id: "doc"}, "text/markdown")
	if err != nil || *job.Id != "job" {
		t.Fatal(job, err)
	}
	stream, err := c.RevisionsExportStream(t.Context(), RevisionsExportRequest{Id: "rev"}, "text/markdown")
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Body.Close()
	b, err := io.ReadAll(stream.Body)
	if err != nil || string(b) != "markdown" {
		t.Fatal(string(b), err)
	}
}

// Compare the independent upstream operation inventory to actual exported
// methods. Execute every method against a recording transport, including the
// multipart and redirect methods. This verifies transport mapping, not server
// permissions or every handler's behavior on a live workspace.
func TestOperationInventory(t *testing.T) {
	content, err := os.ReadFile("../spec/outline.json")
	if err != nil {
		t.Fatal(err)
	}
	var spec struct {
		Paths map[string]struct {
			Post struct {
				OperationID string `json:"operationId"`
			} `json:"post"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(content, &spec); err != nil {
		t.Fatal(err)
	}
	names := map[string]string{"relationships.info": "RelationshipsInfo", "relationships.list": "RelationshipsList"}
	for path, item := range spec.Paths {
		id := item.Post.OperationID
		names[strings.TrimPrefix(path, "/")] = strings.ToUpper(id[:1]) + id[1:]
	}
	declared := Operations()
	if len(spec.Paths) != 153 || len(declared) != len(names) || !slices.IsSorted(declared) {
		t.Fatal(len(spec.Paths), len(declared))
	}
	for _, op := range declared {
		name, exists := names[op]
		if !exists {
			t.Fatal("unexpected operation", op)
		}
		delete(names, op)
		t.Run(op, func(t *testing.T) {
			var called bool
			c := newClient(t, WithHTTPClient(roundTrip(func(req *http.Request) (*http.Response, error) {
				called = true
				if req.Method != "POST" || req.URL.Path != "/outline/api/"+op {
					t.Fatal(req.Method, req.URL.Path)
				}
				return response(200, `{"ok":true}`), nil
			})))
			method := reflect.ValueOf(c).MethodByName(name)
			if !method.IsValid() {
				t.Fatal("missing named method", name)
			}
			params := []reflect.Value{reflect.ValueOf(t.Context())}
			if method.Type().NumIn() == 2 {
				v := reflect.Zero(method.Type().In(1))
				if op == "documents.import" {
					v = reflect.ValueOf(DocumentsImportRequest{File: strings.NewReader(""), Filename: "doc.md"})
				}
				params = append(params, v)
			}
			out := method.Call(params)
			if !out[1].IsNil() || !called {
				t.Fatal(out[1], called)
			}
			if r, ok := out[0].Interface().(*http.Response); ok {
				r.Body.Close()
			}
		})
	}
	if len(names) != 0 {
		t.Fatal(names)
	}
}

func TestWireEnumsAndUnions(t *testing.T) {
	// Discover wire types through every operation and named union branch. For
	// each enum, probe the string values from the independent OpenAPI snapshot.
	// A future server may send new values: the raw value must remain available.
	spec, err := os.ReadFile("../spec/outline.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc any
	if err := json.Unmarshal(spec, &doc); err != nil {
		t.Fatal(err)
	}
	values := map[string]bool{"backlink": true, "similar": true, "documents.update": true, "documentAttachment": true}
	var visitJSON func(any)
	visitJSON = func(node any) {
		switch v := node.(type) {
		case map[string]any:
			if items, ok := v["enum"].([]any); ok {
				for _, a := range items {
					if s, ok := a.(string); ok {
						values[s] = true
					}
				}
			}
			for _, child := range v {
				visitJSON(child)
			}
		case []any:
			for _, child := range v {
				visitJSON(child)
			}
		}
	}
	visitJSON(doc)
	visited := map[reflect.Type]bool{}
	var visit func(reflect.Type)
	visit = func(typ reflect.Type) {
		if visited[typ] {
			return
		}
		visited[typ] = true
		switch typ.Kind() {
		case reflect.Pointer, reflect.Slice, reflect.Map:
			visit(typ.Elem())
			return
		case reflect.String:
			value := reflect.New(typ).Elem()
			valid := value.MethodByName("Valid")
			if !valid.IsValid() {
				return
			}
			matches := 0
			for s := range values {
				v := reflect.New(typ).Elem()
				v.SetString(s)
				if v.MethodByName("Valid").Call(nil)[0].Bool() {
					matches++
				}
			}
			value.SetString("future-unknown-value")
			if matches == 0 || value.MethodByName("Valid").Call(nil)[0].Bool() {
				t.Errorf("incorrect enum validation: %v", typ)
			}
			return
		case reflect.Struct:
			if !strings.HasSuffix(typ.PkgPath(), "/raw") {
				return
			}
			for i := 0; i < typ.NumField(); i++ {
				field := typ.Field(i)
				if field.IsExported() {
					visit(field.Type)
				}
			}
		default:
			return
		}
		// oneOf's From/As/Merge and JSON roundtrip must preserve every arm.
		ptr := reflect.New(typ)
		for i := 0; i < ptr.NumMethod(); i++ {
			m := ptr.Type().Method(i)
			if !strings.HasPrefix(m.Name, "From") {
				continue
			}
			branch := m.Name[len("From"):]
			vtype := m.Type.In(1)
			visit(vtype)
			input := reflect.New(vtype).Elem()
			switch vtype.Kind() {
			case reflect.String:
				input.SetString("value")
			case reflect.Bool:
				input.SetBool(true)
			case reflect.Slice:
				input.Set(reflect.MakeSlice(vtype, 0, 0))
			case reflect.Float32, reflect.Float64:
				input.SetFloat(27)
			}
			for _, prefix := range []string{"From", "Merge"} {
				out := ptr.MethodByName(prefix + branch).Call([]reflect.Value{input})
				if !out[0].IsNil() {
					t.Errorf("%s.%s%s: %v", typ, prefix, branch, out[0])
					continue
				}
				encoded, err := json.Marshal(ptr.Interface())
				if err != nil {
					t.Fatal(err)
				}
				saved := reflect.New(typ)
				if err := json.Unmarshal(encoded, saved.Interface()); err != nil {
					t.Fatal(err)
				}
				decoded := saved.MethodByName("As" + branch).Call(nil)
				if !decoded[1].IsNil() {
					t.Errorf("%v.%s %v", typ, branch, decoded[1])
					continue
				}
				want, _ := json.Marshal(input.Interface())
				got, _ := json.Marshal(decoded[0].Interface())
				if !bytes.Equal(got, want) {
					t.Errorf("%v.%s: %s != %s", typ, branch, got, want)
				}
			}
		}
	}
	client := reflect.TypeOf((*Client)(nil))
	for i := 0; i < client.NumMethod(); i++ {
		method := client.Method(i)
		for j := 2; j < method.Type.NumIn(); j++ {
			visit(method.Type.In(j))
		}
		for j := 0; j < method.Type.NumOut(); j++ {
			visit(method.Type.Out(j))
		}
	}
	if len(visited) < 200 {
		t.Fatal(fmt.Sprintf("only %d wire types examined", len(visited)))
	}
}

func TestTaggedServerEnvelopes(t *testing.T) {
	fixtures := map[string]string{
		"shares.info":                   `{"data":{"shares":[{"id":"s1"}],"sharedTree":{"id":"root","children":[]}}}`,
		"pins.list":                     `{"data":{"pins":[{"id":"p1"}],"documents":[{"id":"d1"}]}}`,
		"notifications.list":            `{"data":{"notifications":[],"unseen":4},"pagination":{"limit":10,"offset":0,"total":14,"nextPath":"/api/notifications.list?offset=10"}}`,
		"collections.group_memberships": `{"data":{"groupMemberships":[{"id":"m1"}],"groups":[]}}`,
		"relationships.list":            `{"data":{"relationships":[{"type":"backlink","documentId":"d1"}],"documents":[]},"pagination":{"limit":2,"offset":0}}`,
		"documents.import":              `{"data":{"id":"compiled-doc"}}`,
	}
	c := newClient(t, WithHTTPClient(roundTrip(func(req *http.Request) (*http.Response, error) {
		op := strings.TrimPrefix(req.URL.Path, "/outline/api/")
		payload, exists := fixtures[op]
		if !exists {
			t.Fatal(op)
		}
		return response(200, payload), nil
	})))
	s, err := c.SharesInfo(t.Context(), SharesInfoRequest{})
	if err != nil || *(*s.Body.Data.Shares)[0].Id != "s1" {
		t.Fatal(s, err)
	}
	p, err := c.PinsList(t.Context(), PinsListRequest{})
	if err != nil || *(*p.Body.Data.Documents)[0].Id != "d1" {
		t.Fatal(p, err)
	}
	n, err := c.NotificationsList(t.Context(), NotificationsListRequest{})
	if err != nil || *n.Body.Data.Unseen != 4 || *n.Body.Pagination.Total != 14 {
		t.Fatal(n, err)
	}
	m, err := c.CollectionsGroupMemberships(t.Context(), CollectionsGroupMembershipsRequest{})
	if err != nil || *(*m.Body.Data.GroupMemberships)[0].Id != "m1" {
		t.Fatal(m, err)
	}
	id := "d1"
	r, err := c.RelationshipsList(t.Context(), RelationshipsListRequest{DocumentId: &id})
	if err != nil || *(*r.Body.Data.Relationships)[0].Type != RelationshipKindBacklink {
		t.Fatal(r, err)
	}
	d, err := c.DocumentsImportFromAttachment(t.Context(), ImportAttachmentRequest{AttachmentID: "a1", CollectionID: "c1"})
	if err != nil || *d.Body.Data.Id != "compiled-doc" {
		t.Fatal(d, err)
	}
}

func TestAdditiveFieldsAndEmptyResponse(t *testing.T) {
	c := newClient(t, WithHTTPClient(roundTrip(func(req *http.Request) (*http.Response, error) {
		if strings.HasSuffix(req.URL.Path, "subscriptions.info") {
			return response(http.StatusNoContent, ""), nil
		}
		return response(http.StatusOK, `{"data":{"id":"d1","upstreamExtension":123},"future":true}`), nil
	})))
	r, err := c.DocumentsInfo(t.Context(), DocumentsInfoRequest{})
	if err != nil || r.Body.Data == nil || !bytes.Contains(r.RawJSON, []byte("upstreamExtension")) || !json.Valid(r.RawJSON) {
		t.Fatal(r, err)
	}
	absent, err := c.SubscriptionsInfo(t.Context(), SubscriptionsInfoRequest{Event: SubscriptionEventDocumentsUpdate})
	if err != nil || absent.StatusCode != 204 || len(absent.RawJSON) != 0 || absent.Body.Data != nil {
		t.Fatal(absent, err)
	}
}

func TestInviteWithoutDelivery(t *testing.T) {
	c := newClient(t, WithHTTPClient(roundTrip(func(req *http.Request) (*http.Response, error) {
		var body struct {
			Invites       []map[string]string `json:"invites"`
			SuppressEmail *bool               `json:"suppressEmail"`
		}
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if req.URL.Path != "/outline/api/users.invite" || body.SuppressEmail == nil || !*body.SuppressEmail || len(body.Invites) != 1 {
			t.Fatal("missing no-delivery flag or incorrect invite count")
		}
		want := map[string]string{"email": "fixture@example.invalid", "name": "Fixture", "role": "member"}
		if !reflect.DeepEqual(body.Invites[0], want) {
			t.Fatalf("invite = %#v", body.Invites[0])
		}
		return response(200, `{"data":{"sent":[],"unsent":[],"users":[]}}`), nil
	})))
	noMail := true
	_, err := c.UsersInvite(t.Context(), UsersInviteRequest{
		Invites:       []Invite{{Email: "fixture@example.invalid", Name: "Fixture", Role: UserRoleMember}},
		SuppressEmail: &noMail,
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestOAuthClientTypeAndRegisteredRedirect(t *testing.T) {
	const callback = "https://example.invalid/callback"
	c := newClient(t, WithHTTPClient(roundTrip(func(req *http.Request) (*http.Response, error) {
		var fields map[string]any
		if err := json.NewDecoder(req.Body).Decode(&fields); err != nil {
			t.Fatal(err)
		}
		switch req.URL.Path {
		case "/outline/api/oauthClients.create":
			if fields["clientType"] != "public" {
				t.Fatal(fields)
			}
		case "/outline/api/oauthClients.update":
			if fields["clientType"] != "confidential" {
				t.Fatal(fields)
			}
		case "/outline/api/oauthClients.info":
			if fields["redirectUri"] != callback {
				t.Fatal(fields)
			}
		default:
			t.Fatal(req.URL.Path)
		}
		return response(200, `{"data":{"id":"c1","clientType":"confidential"}}`), nil
	})))
	public, private := OAuthClientClientTypePublic, OAuthClientClientTypeConfidential
	id := "c1"
	if _, err := c.OauthClientsCreate(t.Context(), OauthClientsCreateRequest{Name: "test", RedirectUris: []string{callback}, ClientType: &public}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.OauthClientsUpdate(t.Context(), OauthClientsUpdateRequest{Id: id, ClientType: &private}); err != nil {
		t.Fatal(err)
	}
	redirect := callback
	result, err := c.OauthClientsInfo(t.Context(), OauthClientsInfoRequest{Id: &id, RedirectUri: &redirect})
	if err != nil || result.Body.Data == nil || result.Body.Data.ClientType == nil || *result.Body.Data.ClientType != private {
		t.Fatal(result, err)
	}
}

func TestRevisionExportAndCollectionImportEnvelopes(t *testing.T) {
	c := newClient(t, WithHTTPClient(roundTrip(func(req *http.Request) (*http.Response, error) {
		if strings.HasSuffix(req.URL.Path, "revisions.export") {
			return response(200, `{"data":"# Snapshot\n\nbody"}`), nil
		}
		return response(200, `{"success":true}`), nil
	})))
	exported, err := c.RevisionsExport(t.Context(), RevisionsExportRequest{Id: "revision"})
	if err != nil || exported.Body.Data == nil || *exported.Body.Data != "# Snapshot\n\nbody" {
		t.Fatalf("revision export: %+v %v", exported, err)
	}
	imported, err := c.CollectionsImport(t.Context(), CollectionsImportRequest{AttachmentId: "a"})
	if err != nil || imported.Body.Success == nil || !*imported.Body.Success {
		t.Fatalf("collection import: %+v %v", imported, err)
	}
}

type closeProbe struct {
	io.Reader
	closed bool
}

func (b *closeProbe) Close() error { b.closed = true; return nil }

func TestTransportFailureClosesReturnedBody(t *testing.T) {
	body := &closeProbe{Reader: strings.NewReader("partial")}
	c := newClient(t, WithHTTPClient(roundTrip(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: body}, io.ErrUnexpectedEOF
	})))
	_, err := c.DocumentsInfo(t.Context(), DocumentsInfoRequest{})
	if !errors.Is(err, io.ErrUnexpectedEOF) || !body.closed {
		t.Fatalf("transport error: %v; closed=%v", err, body.closed)
	}
}

// The observer records headers, even if a successful response later fails JSON
// decoding. Treating its success as application success would lose this error.
func TestObserverDoesNotHideDecodeFailure(t *testing.T) {
	body := &closeProbe{Reader: strings.NewReader(`{"data":`)}
	var events []RequestEvent
	calls := 0
	c := newClient(t, WithObserver(func(_ context.Context, e RequestEvent) {
		events = append(events, e)
	}), WithHTTPClient(roundTrip(func(*http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: body}, nil
	})))
	result, err := c.DocumentsInfo(t.Context(), DocumentsInfoRequest{})
	if err == nil || result != nil || calls != 1 || !body.closed {
		t.Fatalf("decode result=%v error=%v calls=%d closed=%v", result, err, calls, body.closed)
	}
	if len(events) != 1 || events[0].Outcome != "success" || events[0].StatusCode != http.StatusOK {
		t.Fatalf("headers event: %+v", events)
	}
}

func TestRetryAfterDateAndInvalidValues(t *testing.T) {
	for _, value := range []string{time.Now().Add(time.Hour).UTC().Format(http.TimeFormat), "Sat, 01 Jan 2000 00:00:00 GMT", "-1", "invalid"} {
		t.Run(value, func(t *testing.T) {
			body := &closeProbe{Reader: strings.NewReader(`<html>proxy internals must not be copied</html>`)}
			resp := &http.Response{StatusCode: http.StatusTooManyRequests, Header: make(http.Header), Body: body}
			resp.Header.Set("Retry-After", value)
			err := DecodeError("documents.info", resp)
			var apiErr *APIError
			if !errors.As(err, &apiErr) || !errors.Is(err, ErrRateLimited) || !body.closed || strings.Contains(err.Error(), "proxy internals") {
				t.Fatalf("error=%v closed=%v", err, body.closed)
			}
			if value == "-1" || value == "invalid" || strings.Contains(value, "2000") {
				if apiErr.RetryAfter != 0 {
					t.Fatalf("invalid/past retry delay %v", apiErr.RetryAfter)
				}
			} else if apiErr.RetryAfter < 59*time.Minute || apiErr.RetryAfter > time.Hour {
				t.Fatalf("HTTP date retry delay %v", apiErr.RetryAfter)
			}
		})
	}
}

func TestIncompleteTransportResponse(t *testing.T) {
	c := newClient(t, WithHTTPClient(roundTrip(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK}, nil
	})))
	if _, err := c.DocumentsInfo(t.Context(), DocumentsInfoRequest{}); err == nil {
		t.Fatal("transport response with no body accepted")
	}
}

func TestNullablePartialUpdateStates(t *testing.T) {
	for _, tc := range []struct {
		name  string
		color nullable.Nullable[string]
		want  string
	}{
		{"omitted", nil, ""},
		{"null", nullable.NewNullNullable[string](), "null"},
		{"value", nullable.NewNullableWithValue("#abcdef"), `"#abcdef"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newClient(t, WithHTTPClient(roundTrip(func(req *http.Request) (*http.Response, error) {
				var fields map[string]json.RawMessage
				if err := json.NewDecoder(req.Body).Decode(&fields); err != nil {
					t.Fatal(err)
				}
				if string(fields["color"]) != tc.want {
					t.Fatalf("color=%s want=%s", fields["color"], tc.want)
				}
				return response(http.StatusOK, `{"data":{"id":"d"}}`), nil
			})))
			if _, err := c.DocumentsUpdate(t.Context(), DocumentsUpdateRequest{Id: "d", Color: tc.color}); err != nil {
				t.Fatal(err)
			}
		})
	}
	for _, tc := range []struct {
		name nullable.Nullable[string]
		want string
	}{
		{nullable.NewNullNullable[string](), "null"},
		{nullable.NewNullableWithValue("snapshot"), `"snapshot"`},
	} {
		c := newClient(t, WithHTTPClient(roundTrip(func(req *http.Request) (*http.Response, error) {
			var fields map[string]json.RawMessage
			if err := json.NewDecoder(req.Body).Decode(&fields); err != nil {
				t.Fatal(err)
			}
			if string(fields["name"]) != tc.want {
				t.Fatalf("required nullable name=%s want=%s", fields["name"], tc.want)
			}
			return response(http.StatusOK, `{"data":{"id":"r"}}`), nil
		})))
		if _, err := c.RevisionsUpdate(t.Context(), RevisionsUpdateRequest{Id: "r", Name: tc.name}); err != nil {
			t.Fatal(err)
		}
	}
}
