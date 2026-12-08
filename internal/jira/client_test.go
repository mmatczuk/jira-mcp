package jira

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	gojira "github.com/andygrunwald/go-jira"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func makeBody(s string) io.ReadCloser {
	return io.NopCloser(strings.NewReader(s))
}

// newTestClient creates a Client pointed at the given test server URL.
func newTestClient(t *testing.T, serverURL string) *Client {
	t.Helper()
	cfg := Config{
		URL:        serverURL,
		Email:      "test@example.com",
		APIToken:   "token",
		MaxRetries: 3,
		BaseDelay:  time.Millisecond, // fast tests
	}
	c, err := New(cfg)
	require.NoError(t, err)
	return c
}

// --- shouldRetry ---

func TestShouldRetry_429(t *testing.T) {
	c := &Client{cfg: Config{}}
	resp := &gojira.Response{Response: &http.Response{
		StatusCode: http.StatusTooManyRequests,
		Header:     http.Header{},
	}}
	delay, ok := c.shouldRetry(resp)
	assert.True(t, ok)
	assert.Equal(t, time.Duration(0), delay)
}

func TestShouldRetry_429_WithRetryAfter(t *testing.T) {
	c := &Client{cfg: Config{}}
	h := http.Header{}
	h.Set("Retry-After", "5")
	resp := &gojira.Response{Response: &http.Response{
		StatusCode: http.StatusTooManyRequests,
		Header:     h,
	}}
	delay, ok := c.shouldRetry(resp)
	assert.True(t, ok)
	assert.Equal(t, 5*time.Second, delay)
}

func TestShouldRetry_502(t *testing.T) {
	c := &Client{cfg: Config{}}
	resp := &gojira.Response{Response: &http.Response{
		StatusCode: http.StatusBadGateway,
		Header:     http.Header{},
	}}
	_, ok := c.shouldRetry(resp)
	assert.True(t, ok)
}

func TestShouldRetry_503(t *testing.T) {
	c := &Client{cfg: Config{}}
	resp := &gojira.Response{Response: &http.Response{
		StatusCode: http.StatusServiceUnavailable,
		Header:     http.Header{},
	}}
	_, ok := c.shouldRetry(resp)
	assert.True(t, ok)
}

func TestShouldRetry_200(t *testing.T) {
	c := &Client{cfg: Config{}}
	resp := &gojira.Response{Response: &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{},
	}}
	_, ok := c.shouldRetry(resp)
	assert.False(t, ok)
}

func TestShouldRetry_500(t *testing.T) {
	c := &Client{cfg: Config{}}
	resp := &gojira.Response{Response: &http.Response{
		StatusCode: http.StatusInternalServerError,
		Header:     http.Header{},
	}}
	_, ok := c.shouldRetry(resp)
	assert.False(t, ok)
}

func TestShouldRetry_Nil(t *testing.T) {
	c := &Client{cfg: Config{}}
	_, ok := c.shouldRetry(nil)
	assert.False(t, ok)
}

// --- backoff ---

func TestBackoff_UsesRetryAfter(t *testing.T) {
	c := &Client{cfg: Config{BaseDelay: time.Second}}
	d := c.backoff(0, 10*time.Second)
	assert.Equal(t, 10*time.Second, d)
}

func TestBackoff_Exponential(t *testing.T) {
	c := &Client{cfg: Config{BaseDelay: 100 * time.Millisecond}}
	assert.Equal(t, 100*time.Millisecond, c.backoff(0, 0))
	assert.Equal(t, 200*time.Millisecond, c.backoff(1, 0))
	assert.Equal(t, 400*time.Millisecond, c.backoff(2, 0))
}

// --- APIError ---

// TestAPIError_ErrorWithoutWrapped covers a hand-constructed APIError carrying
// only a status: retry always supplies Err, but the type is exported, so Error()
// must describe the status rather than nil-dereference.
func TestAPIError_ErrorWithoutWrapped(t *testing.T) {
	err := &APIError{StatusCode: http.StatusNotFound}
	assert.Equal(t, "jira api error: status 404", err.Error())
	assert.NoError(t, err.Unwrap())
}

// --- enrichError ---

func TestEnrichError_NilResponse(t *testing.T) {
	orig := fmt.Errorf("original")
	err := enrichError(nil, orig)
	assert.Equal(t, orig, err)
}

func TestEnrichError_WithJIRABody(t *testing.T) {
	body := `{"errorMessages":["Issue does not exist"],"errors":{"project":"required"}}`
	resp := &gojira.Response{Response: &http.Response{
		Body: http.NoBody,
	}}
	// Manually set a body reader.
	resp.Body = makeBody(body)

	orig := fmt.Errorf("400 Bad Request")
	err := enrichError(resp, orig)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Issue does not exist")
	assert.Contains(t, err.Error(), "project: required")
}

func TestEnrichError_NonJSONBody(t *testing.T) {
	resp := &gojira.Response{Response: &http.Response{}}
	resp.Body = makeBody("not json")
	orig := fmt.Errorf("original")
	err := enrichError(resp, orig)
	assert.Equal(t, orig, err)
}

func TestEnrichError_EmptyJIRAError(t *testing.T) {
	resp := &gojira.Response{Response: &http.Response{}}
	resp.Body = makeBody(`{"errorMessages":[],"errors":{}}`)
	orig := fmt.Errorf("original")
	err := enrichError(resp, orig)
	assert.Equal(t, orig, err)
}

// --- retry integration via httptest ---

func TestRetry_SucceedsOn429ThenOK(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls < 3 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "10001", "key": "PROJ-1"})
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	key, _, err := c.CreateIssueV3(context.Background(), map[string]any{
		"fields": map[string]any{"summary": "test"},
	})
	require.NoError(t, err)
	assert.Equal(t, "PROJ-1", key)
	assert.Equal(t, 3, calls)
}

func TestRetry_ExhaustsMaxRetries(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	c.cfg.MaxRetries = 2
	_, _, err := c.CreateIssueV3(context.Background(), map[string]any{})
	require.Error(t, err)
	assert.Equal(t, 3, calls) // initial + 2 retries
}

func TestRetry_ContextCancellation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "60")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	c.cfg.BaseDelay = 60 * time.Second // would block forever without cancel

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	_, _, err := c.CreateIssueV3(ctx, map[string]any{})
	require.Error(t, err)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
}

func TestRetry_EnrichesErrorWithFieldDetails(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"errorMessages":["something went wrong"],"errors":{"description":"INVALID_INPUT"}}`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	_, _, err := c.CreateIssueV3(context.Background(), map[string]any{
		"fields": map[string]any{"summary": "test"},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "something went wrong")
	assert.Contains(t, err.Error(), "description: INVALID_INPUT")
}

func TestRetry_WrapsErrorAsAPIError_404(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"errorMessages":["Issue does not exist"]}`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	_, _, err := c.CreateIssueV3(context.Background(), map[string]any{})
	require.Error(t, err)

	var apiErr *APIError
	require.True(t, errors.As(err, &apiErr))
	assert.Equal(t, http.StatusNotFound, apiErr.StatusCode)
	assert.Contains(t, err.Error(), "Issue does not exist")
}

func TestRetry_WrapsErrorAsAPIError_400(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"errorMessages":["something went wrong"],"errors":{"description":"INVALID_INPUT"}}`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	_, _, err := c.CreateIssueV3(context.Background(), map[string]any{
		"fields": map[string]any{"summary": "test"},
	})
	require.Error(t, err)

	// Proves StatusCode carries the actual response status rather than a
	// hardcoded constant: same wrapping path as the 404 case above, but the
	// field is expected to differ.
	var apiErr *APIError
	require.True(t, errors.As(err, &apiErr))
	assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
	assert.Contains(t, err.Error(), "something went wrong")
	assert.Contains(t, err.Error(), "description: INVALID_INPUT")
}

func TestRetry_DoesNotRetry500(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	_, _, err := c.CreateIssueV3(context.Background(), map[string]any{})
	require.Error(t, err)
	assert.Equal(t, 1, calls) // no retry
}

func TestRetry_RetriesOn503(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls < 2 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "1", "key": "P-1"})
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	key, _, err := c.CreateIssueV3(context.Background(), map[string]any{})
	require.NoError(t, err)
	assert.Equal(t, "P-1", key)
	assert.Equal(t, 2, calls)
}

// --- v2 (wiki-markup) endpoints ---

func TestCreateIssueV2_HappyPath(t *testing.T) {
	var gotPath, gotMethod string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotMethod = r.Method
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "10001", "key": "PROJ-7"})
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	key, id, err := c.CreateIssueV2(context.Background(), map[string]any{
		"fields": map[string]any{"summary": "s", "description": "*wiki*"},
	})
	require.NoError(t, err)
	assert.Equal(t, "PROJ-7", key)
	assert.Equal(t, "10001", id)
	assert.Equal(t, "/rest/api/2/issue", gotPath)
	assert.Equal(t, "POST", gotMethod)

	fields := gotBody["fields"].(map[string]any)
	assert.Equal(t, "*wiki*", fields["description"])
}

func TestUpdateIssueV2_HappyPath(t *testing.T) {
	var gotPath, gotMethod string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotMethod = r.Method
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	err := c.UpdateIssueV2(context.Background(), "PROJ-1", map[string]any{
		"fields": map[string]any{"description": "h1. wiki"},
	})
	require.NoError(t, err)
	assert.Equal(t, "/rest/api/2/issue/PROJ-1", gotPath)
	assert.Equal(t, "PUT", gotMethod)
}

func TestUpdateIssueV2_404(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	err := c.UpdateIssueV2(context.Background(), "MISSING-1", map[string]any{})
	require.Error(t, err)
}

func TestAddCommentV2_HappyPath(t *testing.T) {
	var gotPath, gotMethod string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotMethod = r.Method
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "555"})
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	id, err := c.AddCommentV2(context.Background(), "PROJ-1", "{code}wiki{code}")
	require.NoError(t, err)
	assert.Equal(t, "555", id)
	assert.Equal(t, "/rest/api/2/issue/PROJ-1/comment", gotPath)
	assert.Equal(t, "POST", gotMethod)
	assert.Equal(t, "{code}wiki{code}", gotBody["body"])
}

func TestUpdateCommentV2_HappyPath(t *testing.T) {
	var gotPath, gotMethod string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotMethod = r.Method
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "99"})
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	err := c.UpdateCommentV2(context.Background(), "PROJ-1", "99", "h2. edited")
	require.NoError(t, err)
	assert.Equal(t, "/rest/api/2/issue/PROJ-1/comment/99", gotPath)
	assert.Equal(t, "PUT", gotMethod)
	assert.Equal(t, "h2. edited", gotBody["body"])
}

// --- Changelog total ---

func TestGetIssue_ChangelogTotal(t *testing.T) {
	tests := []struct {
		name      string
		body      string
		wantTotal int
	}{
		{
			name: "changelog expanded",
			body: `{"id":"1","key":"PROJ-1","fields":{"summary":"s"},
				"changelog":{"startAt":0,"maxResults":100,"total":112,"histories":[{"id":"7","created":"2026-10-13T08:51:54.880+0100"}]}}`,
			wantTotal: 112,
		},
		{
			name:      "no changelog",
			body:      `{"id":"1","key":"PROJ-1","fields":{"summary":"s"}}`,
			wantTotal: 0,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var gotPath, gotQuery string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotPath = r.URL.Path
				gotQuery = r.URL.RawQuery
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			c := newTestClient(t, srv.URL)
			issue, changelogTotal, err := c.GetIssue(context.Background(), "PROJ-1", &GetQueryOptions{Fields: "summary", Expand: "changelog"})
			require.NoError(t, err)
			assert.Equal(t, "/rest/api/2/issue/PROJ-1", gotPath)
			assert.Equal(t, "expand=changelog&fields=summary", gotQuery)
			assert.Equal(t, "PROJ-1", issue.Key)
			assert.Equal(t, "s", issue.Fields.Summary)
			assert.Equal(t, tc.wantTotal, changelogTotal)
			if tc.wantTotal > 0 {
				require.NotNil(t, issue.Changelog)
				assert.Len(t, issue.Changelog.Histories, 1)
			}
		})
	}
}

func TestSearchIssues_ChangelogTotals(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"issues":[
			{"id":"1","key":"PROJ-1","fields":{"summary":"a"},
				"changelog":{"startAt":0,"maxResults":40,"total":112,"histories":[{"id":"7"}]}},
			{"id":"2","key":"PROJ-2","fields":{"summary":"b"}}
		],"nextPageToken":"next"}`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	sr, err := c.SearchIssues(context.Background(), "project = PROJ", &SearchOptionsV3{Expand: "changelog"})
	require.NoError(t, err)
	require.Len(t, sr.Issues, 2)
	assert.Equal(t, "PROJ-1", sr.Issues[0].Key)
	assert.Equal(t, "b", sr.Issues[1].Fields.Summary)
	assert.Equal(t, "next", sr.NextPageToken)
	assert.Equal(t, map[string]int{"1": 112}, sr.ChangelogTotals)
}

func TestSearchIssues_ADFTextFields(t *testing.T) {
	const doc = `{"type":"doc","version":1,"content":[{"type":"paragraph","content":[{"type":"text","text":"Hello"}]}]}`
	tests := []struct {
		name   string
		fields string
		check  func(t *testing.T, f *IssueFields)
	}{
		{
			name:   "description as ADF",
			fields: `{"description":` + doc + `}`,
			check: func(t *testing.T, f *IssueFields) {
				assert.Equal(t, "Hello", f.Description)
			},
		},
		{
			name:   "description as string",
			fields: `{"description":"h1. Title"}`,
			check: func(t *testing.T, f *IssueFields) {
				assert.Equal(t, "h1. Title", f.Description)
			},
		},
		{
			name:   "environment as ADF",
			fields: `{"environment":` + doc + `}`,
			check: func(t *testing.T, f *IssueFields) {
				assert.Equal(t, "Hello", f.Environment)
			},
		},
		{
			name:   "comment body as ADF",
			fields: `{"comment":{"total":1,"comments":[{"id":"9","body":` + doc + `}]}}`,
			check: func(t *testing.T, f *IssueFields) {
				require.NotNil(t, f.Comments)
				require.Len(t, f.Comments.Comments, 1)
				assert.Equal(t, "9", f.Comments.Comments[0].ID)
				assert.Equal(t, "Hello", f.Comments.Comments[0].Body)
			},
		},
		{
			name:   "worklog comment as ADF",
			fields: `{"worklog":{"total":1,"worklogs":[{"id":"5","comment":` + doc + `}]}}`,
			check: func(t *testing.T, f *IssueFields) {
				require.NotNil(t, f.Worklog)
				require.Len(t, f.Worklog.Worklogs, 1)
				assert.Equal(t, "Hello", f.Worklog.Worklogs[0].Comment)
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"issues":[{"id":"1","key":"PROJ-1","fields":` + tc.fields + `}]}`))
			}))
			defer srv.Close()

			c := newTestClient(t, srv.URL)
			sr, err := c.SearchIssues(context.Background(), "project = PROJ", &SearchOptionsV3{Fields: []string{"*all"}})
			require.NoError(t, err)
			require.Len(t, sr.Issues, 1)
			tc.check(t, sr.Issues[0].Fields)
		})
	}
}

// --- Issue link types ---

func TestIssueLinkType_JSONUnmarshal(t *testing.T) {
	tests := []struct {
		name string
		json string
		want IssueLinkType
	}{
		{
			name: "blocks",
			json: `{"id":"10000","name":"Blocks","inward":"is blocked by","outward":"blocks"}`,
			want: IssueLinkType{ID: "10000", Name: "Blocks", Inward: "is blocked by", Outward: "blocks"},
		},
		{
			name: "relates",
			json: `{"id":"10001","name":"Relates","inward":"relates to","outward":"relates to"}`,
			want: IssueLinkType{ID: "10001", Name: "Relates", Inward: "relates to", Outward: "relates to"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var got IssueLinkType
			require.NoError(t, json.Unmarshal([]byte(tc.json), &got))
			assert.Equal(t, tc.want, got)
		})
	}
}

// --- GetIssueLinkTypes ---

func TestGetIssueLinkTypes_Success(t *testing.T) {
	var gotPath, gotMethod string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotMethod = r.Method
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"issueLinkTypes":[
			{"id":"10000","name":"Blocks","inward":"is blocked by","outward":"blocks"},
			{"id":"10001","name":"Relates","inward":"relates to","outward":"relates to"}
		]}`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	got, err := c.GetIssueLinkTypes(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "/rest/api/3/issueLinkType", gotPath)
	assert.Equal(t, "GET", gotMethod)
	require.Len(t, got, 2)
	assert.Equal(t, IssueLinkType{ID: "10000", Name: "Blocks", Inward: "is blocked by", Outward: "blocks"}, got[0])
	assert.Equal(t, "Relates", got[1].Name)
}

func TestGetIssueLinkTypes_Error_404(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	_, err := c.GetIssueLinkTypes(context.Background())
	require.Error(t, err)
}

// --- GetRemoteLinks ---

func TestGetRemoteLinks_Success(t *testing.T) {
	var gotPath, gotMethod string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotMethod = r.Method
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[
			{
				"id": 10000,
				"self": "https://example.atlassian.net/rest/api/3/issue/PROJ-1/remotelink/10000",
				"globalId": "system=https://example.com&id=1",
				"application": {"type": "com.acme.tracker", "name": "My Tracker"},
				"relationship": "causes",
				"object": {
					"url": "https://example.com/ticket/1",
					"title": "EXT-1",
					"summary": "External issue",
					"icon": {"url16x16": "https://example.com/icon.png", "title": "Ticket"},
					"status": {"resolved": true, "icon": {"url16x16": "https://example.com/s.png", "title": "Done", "link": "https://example.com/s"}}
				}
			},
			{
				"id": 10001,
				"object": {"url": "https://example.com/doc", "title": "Spec"}
			}
		]`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	got, err := c.GetRemoteLinks(context.Background(), "PROJ-1")
	require.NoError(t, err)
	assert.Equal(t, "/rest/api/3/issue/PROJ-1/remotelink", gotPath)
	assert.Equal(t, "GET", gotMethod)
	require.Len(t, got, 2)

	assert.Equal(t, 10000, got[0].ID)
	assert.Equal(t, "system=https://example.com&id=1", got[0].GlobalID)
	assert.Equal(t, "causes", got[0].Relationship)
	require.NotNil(t, got[0].Application)
	assert.Equal(t, "My Tracker", got[0].Application.Name)
	assert.Equal(t, "com.acme.tracker", got[0].Application.Type)
	assert.Equal(t, "https://example.com/ticket/1", got[0].Object.URL)
	assert.Equal(t, "EXT-1", got[0].Object.Title)
	assert.Equal(t, "External issue", got[0].Object.Summary)
	require.NotNil(t, got[0].Object.Status)
	assert.True(t, got[0].Object.Status.Resolved)

	assert.Equal(t, 10001, got[1].ID)
	assert.Equal(t, "https://example.com/doc", got[1].Object.URL)
	assert.Equal(t, "Spec", got[1].Object.Title)
	assert.Nil(t, got[1].Application)
	assert.Nil(t, got[1].Object.Status)
}

func TestGetRemoteLinks_Empty(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[]`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	got, err := c.GetRemoteLinks(context.Background(), "PROJ-1")
	require.NoError(t, err)
	assert.Empty(t, got)
}

func TestGetRemoteLinks_Error_404(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	_, err := c.GetRemoteLinks(context.Background(), "PROJ-1")
	require.Error(t, err)
}

// --- CreateOrUpdateRemoteLink ---

func TestCreateOrUpdateRemoteLink_FullPayload(t *testing.T) {
	var gotPath, gotMethod string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotMethod = r.Method
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id": 10000, "self": "https://example.com/rest/api/3/issue/PROJ-1/remotelink/10000"}`))
	}))
	defer srv.Close()

	resolved := true
	c := newTestClient(t, srv.URL)
	got, err := c.CreateOrUpdateRemoteLink(context.Background(), "PROJ-1", CreateOrUpdateRemoteLinkInput{
		URL:      "https://example.com/doc/1",
		Title:    "State map",
		GlobalID: "system=example.com/document=1",
		Application: &RemoteLinkApp{
			Type: "com.example.tool",
			Name: "Example Tool",
		},
		Resolved: &resolved,
	})
	require.NoError(t, err)
	assert.Equal(t, "/rest/api/3/issue/PROJ-1/remotelink", gotPath)
	assert.Equal(t, "POST", gotMethod)

	assert.Equal(t, "system=example.com/document=1", gotBody["globalId"])
	application, ok := gotBody["application"].(map[string]any)
	require.True(t, ok, "application should be an object")
	assert.Equal(t, "com.example.tool", application["type"])
	assert.Equal(t, "Example Tool", application["name"])

	object, ok := gotBody["object"].(map[string]any)
	require.True(t, ok, "object should be an object")
	assert.Equal(t, "https://example.com/doc/1", object["url"])
	assert.Equal(t, "State map", object["title"])
	status, ok := object["status"].(map[string]any)
	require.True(t, ok, "status should be an object when Resolved is set")
	assert.Equal(t, true, status["resolved"])

	require.NotNil(t, got)
	assert.Equal(t, 10000, got.ID)
	assert.Equal(t, "https://example.com/rest/api/3/issue/PROJ-1/remotelink/10000", got.Self)
	assert.True(t, got.Created, "201 response should report Created=true")
}

func TestCreateOrUpdateRemoteLink_MinimalPayload(t *testing.T) {
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id": 10001, "self": "https://example.com/rest/api/3/issue/PROJ-1/remotelink/10001"}`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	_, err := c.CreateOrUpdateRemoteLink(context.Background(), "PROJ-1", CreateOrUpdateRemoteLinkInput{
		URL:   "https://example.com/doc/2",
		Title: "Minimal link",
	})
	require.NoError(t, err)

	_, hasGlobalID := gotBody["globalId"]
	assert.False(t, hasGlobalID, "globalId key must be absent when GlobalID is empty")
	_, hasApplication := gotBody["application"]
	assert.False(t, hasApplication, "application key must be absent when Application is nil")

	object, ok := gotBody["object"].(map[string]any)
	require.True(t, ok, "object should be an object")
	assert.Equal(t, "https://example.com/doc/2", object["url"])
	assert.Equal(t, "Minimal link", object["title"])
	_, hasStatus := object["status"]
	assert.False(t, hasStatus, "status key must be absent when Resolved is nil")
	_, hasSummary := object["summary"]
	assert.False(t, hasSummary, "summary key must be absent when unset")
}

func TestCreateOrUpdateRemoteLink_ResolvedFalse(t *testing.T) {
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id": 10002, "self": "https://example.com/rest/api/3/issue/PROJ-1/remotelink/10002"}`))
	}))
	defer srv.Close()

	resolved := false
	c := newTestClient(t, srv.URL)
	_, err := c.CreateOrUpdateRemoteLink(context.Background(), "PROJ-1", CreateOrUpdateRemoteLinkInput{
		URL:      "https://example.com/doc/3",
		Title:    "Open item",
		Resolved: &resolved,
	})
	require.NoError(t, err)

	object, ok := gotBody["object"].(map[string]any)
	require.True(t, ok, "object should be an object")
	status, ok := object["status"].(map[string]any)
	require.True(t, ok, "status should be an object when Resolved is set, even to false")
	assert.Equal(t, false, status["resolved"], "explicit false must reach Jira, not be omitted")
}

func TestCreateOrUpdateRemoteLink_SendsRelationship(t *testing.T) {
	tests := []struct {
		name         string
		relationship string
		wantPresent  bool
	}{
		{name: "set", relationship: "Wiki Page", wantPresent: true},
		{name: "empty", relationship: "", wantPresent: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var gotBody map[string]any
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_ = json.NewDecoder(r.Body).Decode(&gotBody)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusCreated)
				_, _ = w.Write([]byte(`{"id": 10003, "self": "https://example.com/rest/api/3/issue/PROJ-1/remotelink/10003"}`))
			}))
			defer srv.Close()

			c := newTestClient(t, srv.URL)
			_, err := c.CreateOrUpdateRemoteLink(context.Background(), "PROJ-1", CreateOrUpdateRemoteLinkInput{
				URL:          "https://example.com/wiki/pages/viewpage.action?pageId=1",
				Title:        "Design",
				Relationship: tt.relationship,
			})
			require.NoError(t, err)

			got, has := gotBody["relationship"]
			if !tt.wantPresent {
				assert.False(t, has, "relationship key must be absent when Relationship is empty")
				return
			}
			require.True(t, has, "relationship key must be present when Relationship is set")
			assert.Equal(t, tt.relationship, got)
		})
	}
}

func TestCreateOrUpdateRemoteLink_Updated200(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id": 10000, "self": "https://example.com/rest/api/3/issue/PROJ-1/remotelink/10000"}`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	got, err := c.CreateOrUpdateRemoteLink(context.Background(), "PROJ-1", CreateOrUpdateRemoteLinkInput{
		URL:      "https://example.com/doc/1",
		Title:    "State map",
		GlobalID: "system=example.com/document=1",
	})
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.False(t, got.Created, "200 response should report Created=false")
	assert.Equal(t, 10000, got.ID)
}

func TestCreateOrUpdateRemoteLink_Error_400(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"errorMessages":["url is not a valid URL"]}`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	_, err := c.CreateOrUpdateRemoteLink(context.Background(), "PROJ-1", CreateOrUpdateRemoteLinkInput{
		URL:   "not-a-url",
		Title: "Bad link",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "url is not a valid URL")
}

// --- DeleteRemoteLink ---

func TestDeleteRemoteLink_ByLinkID(t *testing.T) {
	var gotPath, gotMethod, gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotMethod = r.Method
		gotQuery = r.URL.RawQuery
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	err := c.DeleteRemoteLink(context.Background(), "PROJ-1", "10042", "")
	require.NoError(t, err)
	assert.Equal(t, "/rest/api/3/issue/PROJ-1/remotelink/10042", gotPath)
	assert.Equal(t, "DELETE", gotMethod)
	assert.Empty(t, gotQuery)
}

func TestDeleteRemoteLink_ByGlobalID(t *testing.T) {
	var gotPath, gotMethod string
	var gotGlobalID string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotMethod = r.Method
		gotGlobalID = r.URL.Query().Get("globalId")
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	globalID := "system=example.com/document=1&x=y"
	c := newTestClient(t, srv.URL)
	err := c.DeleteRemoteLink(context.Background(), "PROJ-1", "", globalID)
	require.NoError(t, err)
	assert.Equal(t, "/rest/api/3/issue/PROJ-1/remotelink", gotPath)
	assert.Equal(t, "DELETE", gotMethod)
	assert.Equal(t, globalID, gotGlobalID, "the '=' and '/' in globalID must round-trip through URL encoding")
}

func TestDeleteRemoteLink_Error_404(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"errorMessages":["No remote link with id 9999 exists"]}`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	err := c.DeleteRemoteLink(context.Background(), "PROJ-1", "9999", "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "No remote link with id 9999 exists")
	// Pinned: the jiramcp handler's 404 detection now branches on the typed
	// *APIError.StatusCode rather than matching error text, so a go-jira
	// upgrade that rewords CheckResponse can no longer silently degrade the
	// friendly hint.
	var apiErr *APIError
	require.True(t, errors.As(err, &apiErr))
	assert.Equal(t, http.StatusNotFound, apiErr.StatusCode)
}

func TestDeleteRemoteLink_NeitherIDSet(t *testing.T) {
	requested := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requested = true
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	err := c.DeleteRemoteLink(context.Background(), "PROJ-1", "", "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "at least one of linkID or globalID must be set")
	assert.False(t, requested, "no HTTP request should be made when neither id is set")
}

// --- CreateIssueLink ---

func TestCreateIssueLink_NoComment(t *testing.T) {
	var gotPath, gotMethod string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotMethod = r.Method
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	err := c.CreateIssueLink(context.Background(), CreateIssueLinkInput{
		Type:         "Blocks",
		InwardIssue:  "PROJ-1",
		OutwardIssue: "PROJ-2",
	})
	require.NoError(t, err)
	assert.Equal(t, "/rest/api/3/issueLink", gotPath)
	assert.Equal(t, "POST", gotMethod)

	require.Equal(t, "Blocks", gotBody["type"].(map[string]any)["name"])
	require.Equal(t, "PROJ-1", gotBody["inwardIssue"].(map[string]any)["key"])
	require.Equal(t, "PROJ-2", gotBody["outwardIssue"].(map[string]any)["key"])
	_, hasComment := gotBody["comment"]
	assert.False(t, hasComment, "comment key must be absent when input.Comment is nil")
}

func TestCreateIssueLink_WithADFComment(t *testing.T) {
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()

	adf := map[string]any{
		"version": 1, "type": "doc",
		"content": []any{map[string]any{"type": "paragraph"}},
	}

	c := newTestClient(t, srv.URL)
	err := c.CreateIssueLink(context.Background(), CreateIssueLinkInput{
		Type:         "Blocks",
		InwardIssue:  "PROJ-1",
		OutwardIssue: "PROJ-2",
		Comment:      &IssueLinkComment{Body: adf},
	})
	require.NoError(t, err)

	commentMap, ok := gotBody["comment"].(map[string]any)
	require.True(t, ok, "comment should be an object")
	assert.Equal(t, "doc", commentMap["body"].(map[string]any)["type"])
}

func TestCreateIssueLink_Error_400(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"errorMessages":["Issue does not exist"]}`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	err := c.CreateIssueLink(context.Background(), CreateIssueLinkInput{
		Type: "Blocks", InwardIssue: "X-1", OutwardIssue: "X-2",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Issue does not exist")
}

// --- DeleteIssueLink ---

func TestDeleteIssueLink_Success(t *testing.T) {
	var gotPath, gotMethod string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotMethod = r.Method
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	err := c.DeleteIssueLink(context.Background(), "10042")
	require.NoError(t, err)
	assert.Equal(t, "/rest/api/3/issueLink/10042", gotPath)
	assert.Equal(t, "DELETE", gotMethod)
}

func TestDeleteIssueLink_NotFound(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"errorMessages":["No link with id 9999 exists"]}`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	err := c.DeleteIssueLink(context.Background(), "9999")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "No link with id 9999 exists")
}

// --- GetFieldOptions multi-context ---

func TestGetFieldOptions_MultipleContexts(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/rest/api/3/field/cf_1/context":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"values": []map[string]any{{"id": "ctx1"}, {"id": "ctx2"}},
			})
		case "/rest/api/3/field/cf_1/context/ctx1/option":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"values": []map[string]any{{"id": "opt1", "value": "A"}, {"id": "opt2", "value": "B"}},
			})
		case "/rest/api/3/field/cf_1/context/ctx2/option":
			_ = json.NewEncoder(w).Encode(map[string]any{
				// opt2 appears in both contexts — should be deduplicated.
				"values": []map[string]any{{"id": "opt2", "value": "B"}, {"id": "opt3", "value": "C"}},
			})
		}
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	opts, err := c.GetFieldOptions(context.Background(), "cf_1")
	require.NoError(t, err)
	assert.Len(t, opts, 3) // opt1, opt2 (deduped), opt3
	assert.Equal(t, 3, calls)
}

func TestGetFieldOptions_NoContexts(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"values": []any{}})
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	opts, err := c.GetFieldOptions(context.Background(), "cf_1")
	require.NoError(t, err)
	assert.Empty(t, opts)
}

// --- GetAttachmentMeta ---

func TestGetAttachmentMeta(t *testing.T) {
	t.Run("string id", func(t *testing.T) {
		var gotPath string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotPath = r.URL.Path
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"id": "10100",
				"filename": "build.log",
				"size": 1234,
				"mimeType": "text/plain",
				"created": "2025-03-12T10:23:45.000-0700"
			}`))
		}))
		defer srv.Close()

		c := newTestClient(t, srv.URL)
		att, err := c.GetAttachmentMeta(context.Background(), "10100")
		require.NoError(t, err)
		assert.Equal(t, "/rest/api/3/attachment/10100", gotPath)
		require.NotNil(t, att)
		assert.Equal(t, "10100", att.ID)
		assert.Equal(t, "build.log", att.Filename)
		assert.Equal(t, 1234, att.Size)
		assert.Equal(t, "text/plain", att.MimeType)
		assert.Equal(t, "2025-03-12T10:23:45.000-0700", att.Created)
	})

	t.Run("numeric id", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id": 10100, "filename": "f.txt", "size": 5, "mimeType": "text/plain"}`))
		}))
		defer srv.Close()

		c := newTestClient(t, srv.URL)
		att, err := c.GetAttachmentMeta(context.Background(), "10100")
		require.NoError(t, err)
		require.NotNil(t, att)
		assert.Equal(t, "10100", att.ID)
	})

	t.Run("404", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNotFound)
		}))
		defer srv.Close()

		c := newTestClient(t, srv.URL)
		_, err := c.GetAttachmentMeta(context.Background(), "missing")
		require.Error(t, err)
	})

	t.Run("retries on 429", func(t *testing.T) {
		calls := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			calls++
			if calls < 2 {
				w.Header().Set("Retry-After", "0")
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"10100","filename":"f.txt"}`))
		}))
		defer srv.Close()

		c := newTestClient(t, srv.URL)
		att, err := c.GetAttachmentMeta(context.Background(), "10100")
		require.NoError(t, err)
		assert.Equal(t, "f.txt", att.Filename)
		assert.Equal(t, 2, calls)
	})
}

// --- GetAttachmentBody ---

func TestGetAttachmentBody(t *testing.T) {
	t.Run("under cap", func(t *testing.T) {
		body := []byte("hello, world\n")
		var gotPath string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotPath = r.URL.Path
			_, _ = w.Write(body)
		}))
		defer srv.Close()

		c := newTestClient(t, srv.URL)
		got, err := c.GetAttachmentBody(context.Background(), "10100", 1024)
		require.NoError(t, err)
		assert.Equal(t, body, got)
		assert.Contains(t, gotPath, "/attachment/")
		assert.Contains(t, gotPath, "10100")
	})

	t.Run("at cap", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("12345"))
		}))
		defer srv.Close()

		c := newTestClient(t, srv.URL)
		got, err := c.GetAttachmentBody(context.Background(), "10100", 5)
		require.NoError(t, err)
		assert.Equal(t, []byte("12345"), got)
	})

	t.Run("over cap", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("123456"))
		}))
		defer srv.Close()

		c := newTestClient(t, srv.URL)
		_, err := c.GetAttachmentBody(context.Background(), "10100", 5)
		require.Error(t, err)
		assert.ErrorIs(t, err, ErrAttachmentTooLarge)
		// The HTTP call itself succeeded (200) — the cap is our own rule, so the
		// status carries no failure information and must not be wrapped as an
		// APIError. Callers branch on APIError to mean "Jira rejected this".
		var apiErr *APIError
		assert.NotErrorAs(t, err, &apiErr)
	})

	t.Run("404", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNotFound)
		}))
		defer srv.Close()

		c := newTestClient(t, srv.URL)
		_, err := c.GetAttachmentBody(context.Background(), "missing", 1024)
		require.Error(t, err)
		assert.NotErrorIs(t, err, ErrAttachmentTooLarge)
	})
}

// --- PostAttachmentText ---

func TestPostAttachmentText(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		var gotPath, gotMethod, gotXSRF, gotContentType string
		var gotBody []byte
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotPath = r.URL.Path
			gotMethod = r.Method
			gotXSRF = r.Header.Get("X-Atlassian-Token")
			gotContentType = r.Header.Get("Content-Type")
			gotBody, _ = io.ReadAll(r.Body)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[{"id":"20001","filename":"out.log","size":3,"mimeType":"text/plain"}]`))
		}))
		defer srv.Close()

		c := newTestClient(t, srv.URL)
		att, err := c.PostAttachmentText(context.Background(), "PROJ-1", "out.log", "abc")
		require.NoError(t, err)
		require.NotNil(t, att)
		assert.Equal(t, "20001", att.ID)
		assert.Equal(t, "out.log", att.Filename)
		assert.Contains(t, gotPath, "/issue/PROJ-1/attachments")
		assert.Equal(t, "POST", gotMethod)
		assert.Equal(t, "nocheck", gotXSRF)
		assert.Contains(t, gotContentType, "multipart/form-data")
		assert.Contains(t, string(gotBody), "abc")
		assert.Contains(t, string(gotBody), `filename="out.log"`)
	})

	t.Run("empty array", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[]`))
		}))
		defer srv.Close()

		c := newTestClient(t, srv.URL)
		_, err := c.PostAttachmentText(context.Background(), "PROJ-1", "f.txt", "x")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "returned no metadata")
	})

	t.Run("404", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNotFound)
		}))
		defer srv.Close()

		c := newTestClient(t, srv.URL)
		_, err := c.PostAttachmentText(context.Background(), "MISSING-1", "f.txt", "x")
		require.Error(t, err)
	})
}

// --- DeleteAttachment ---

func TestDeleteAttachment(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		var gotPath, gotMethod string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotPath = r.URL.Path
			gotMethod = r.Method
			w.WriteHeader(http.StatusNoContent)
		}))
		defer srv.Close()

		c := newTestClient(t, srv.URL)
		err := c.DeleteAttachment(context.Background(), "10100")
		require.NoError(t, err)
		assert.Contains(t, gotPath, "/attachment/10100")
		assert.Equal(t, "DELETE", gotMethod)
	})

	t.Run("404", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNotFound)
		}))
		defer srv.Close()

		c := newTestClient(t, srv.URL)
		err := c.DeleteAttachment(context.Background(), "missing")
		require.Error(t, err)
	})
}

// --- attachmentID polymorphic decoder ---

func TestAttachmentID_UnmarshalJSON(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    string
		wantErr bool
	}{
		{name: "string", input: `"10100"`, want: "10100"},
		{name: "number", input: `10100`, want: "10100"},
		{name: "null", input: `null`, want: ""},
		{name: "malformed", input: `{`, wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var id attachmentID
			err := json.Unmarshal([]byte(tc.input), &id)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, string(id))
		})
	}
}

// --- GetConfluenceAppID ---

func TestGetConfluenceAppID_FromApplinksManifest(t *testing.T) {
	var paths []string
	var gotAccept string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		gotAccept = r.Header.Get("Accept")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"11111111-1111-1111-1111-111111111111","typeId":"confluence"}`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	got, err := c.GetConfluenceAppID(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "11111111-1111-1111-1111-111111111111", got)
	assert.Equal(t, []string{"/wiki/rest/applinks/1.0/manifest"}, paths)
	// The applink manifest serves XML unless JSON is asked for explicitly.
	assert.Equal(t, "application/json", gotAccept)

	// A second call is served from the cache — the appId never changes for a site.
	got, err = c.GetConfluenceAppID(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "11111111-1111-1111-1111-111111111111", got)
	assert.Len(t, paths, 1, "second call must not hit the network")
}

func TestGetConfluenceAppID_FallsBackToCloudID(t *testing.T) {
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/wiki/rest/applinks/1.0/manifest" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"message":"Only an admin can access this resource."}`))
			return
		}
		_, _ = w.Write([]byte(`{"cloudId":"22222222-2222-2222-2222-222222222222"}`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	got, err := c.GetConfluenceAppID(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "22222222-2222-2222-2222-222222222222", got)
	assert.Equal(t, []string{"/wiki/rest/applinks/1.0/manifest", "/_edge/tenant_info"}, paths)
}

func TestGetConfluenceAppID_BothSourcesFail(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	_, err := c.GetConfluenceAppID(context.Background())
	require.Error(t, err)
}
