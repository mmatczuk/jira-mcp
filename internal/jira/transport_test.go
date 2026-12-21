package jira

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"log"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	gojira "github.com/andygrunwald/go-jira"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testEmail   = "test@example.com"
	testCloudID = "cloud-1"
)

type recordedRequest struct {
	path, query, auth string
}

// recorder is an http.Handler that keeps what it received and answers with
// the status and body that respond returns.
type recorder struct {
	mu       sync.Mutex
	requests []recordedRequest
	respond  func(r *http.Request) (int, string)
}

func (rec *recorder) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rec.mu.Lock()
	rec.requests = append(rec.requests, recordedRequest{
		path: r.URL.Path, query: r.URL.RawQuery, auth: r.Header.Get("Authorization"),
	})
	rec.mu.Unlock()

	status, body := http.StatusOK, "{}"
	if rec.respond != nil {
		status, body = rec.respond(r)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(body))
}

func (rec *recorder) all() []recordedRequest {
	rec.mu.Lock()
	defer rec.mu.Unlock()
	return append([]recordedRequest(nil), rec.requests...)
}

func basicHeader(token string) string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(testEmail+":"+token))
}

// newScopedClient returns a scoped-token client whose site serves tenant_info
// and whose gateway is the given recorder.
func newScopedClient(t *testing.T, gateway *recorder, mutate func(*Config)) (c *Client, site *recorder) {
	t.Helper()
	site = &recorder{respond: func(*http.Request) (int, string) {
		return http.StatusOK, `{"cloudId":"` + testCloudID + `"}`
	}}
	siteSrv := httptest.NewServer(site)
	t.Cleanup(siteSrv.Close)
	gatewaySrv := httptest.NewServer(gateway)
	t.Cleanup(gatewaySrv.Close)

	cfg := Config{
		URL:        siteSrv.URL,
		Email:      testEmail,
		APIToken:   "token",
		TokenType:  TokenTypeScoped,
		GatewayURL: gatewaySrv.URL,
		BaseDelay:  time.Millisecond,
	}
	if mutate != nil {
		mutate(&cfg)
	}
	c, err := New(cfg)
	require.NoError(t, err)
	return c, site
}

func TestNew_RequiresTokenOrTokenSource(t *testing.T) {
	tests := []struct {
		name    string
		cfg     Config
		wantErr bool
	}{
		{name: "APIToken alone", cfg: Config{APIToken: "tok"}},
		{name: "TokenSource alone", cfg: Config{TokenSource: NewStaticToken("tok")}},
		{name: "neither", cfg: Config{}, wantErr: true},
		{name: "unknown token type", cfg: Config{APIToken: "tok", TokenType: "oauth"}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.cfg.URL = "https://example.atlassian.net"
			_, err := New(tt.cfg)
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestClient_ClassicSendsRequestsToSite(t *testing.T) {
	site := &recorder{}
	srv := httptest.NewServer(site)
	defer srv.Close()

	_, err := newTestClient(t, srv.URL).GetMyself(context.Background())
	require.NoError(t, err)

	got := site.all()
	require.Len(t, got, 1)
	assert.Equal(t, "/rest/api/3/myself", got[0].path)
	assert.Equal(t, basicHeader("token"), got[0].auth)
}

func TestClient_ScopedSendsRequestsToGateway(t *testing.T) {
	gateway := &recorder{respond: func(r *http.Request) (int, string) {
		if r.URL.Path == "/ex/jira/"+testCloudID+"/rest/api/3/user/search" {
			return http.StatusOK, "[]"
		}
		return http.StatusOK, `{"values":[],"isLast":true}`
	}}
	c, site := newScopedClient(t, gateway, nil)
	ctx := context.Background()

	_, err := c.SearchUsers(ctx, "a b")
	require.NoError(t, err)
	_, _, err = c.GetAllBoards(ctx, &gojira.BoardListOptions{ProjectKeyOrID: "PROJ"})
	require.NoError(t, err)

	got := gateway.all()
	require.Len(t, got, 2)
	assert.Equal(t, "/ex/jira/"+testCloudID+"/rest/api/3/user/search", got[0].path)
	assert.Equal(t, "query=a+b&maxResults=10", got[0].query)
	assert.Equal(t, "/ex/jira/"+testCloudID+"/rest/agile/1.0/board", got[1].path)
	assert.Contains(t, got[1].query, "projectKeyOrId=PROJ")
	for _, r := range got {
		assert.Equal(t, basicHeader("token"), r.auth)
	}

	tenantInfo := site.all()
	require.Len(t, tenantInfo, 1, "the cloudId is resolved once")
	assert.Equal(t, "/_edge/tenant_info", tenantInfo[0].path)
	assert.Empty(t, tenantInfo[0].auth)
}

func TestClient_401InvalidatesToken(t *testing.T) {
	counter := filepath.Join(t.TempDir(), "n")
	script := "n=$(cat '" + counter + "' 2>/dev/null || echo 0); n=$((n+1)); echo $n > '" + counter + "'; echo tok-$n"
	gateway := &recorder{respond: func(r *http.Request) (int, string) {
		if r.Header.Get("Authorization") == basicHeader("tok-1") {
			return http.StatusUnauthorized, "{}"
		}
		return http.StatusOK, "{}"
	}}
	c, _ := newScopedClient(t, gateway, func(cfg *Config) {
		cfg.APIToken = ""
		cfg.TokenSource = NewCommandToken("sh", "-c", script)
	})
	ctx := context.Background()

	_, err := c.GetMyself(ctx)
	var apiErr *APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, http.StatusUnauthorized, apiErr.StatusCode)

	_, err = c.GetMyself(ctx)
	require.NoError(t, err)

	got := gateway.all()
	require.Len(t, got, 2)
	assert.Equal(t, basicHeader("tok-2"), got[1].auth)
}

func TestClient_ScopedAuthErrorHasHint(t *testing.T) {
	tests := []struct {
		name      string
		tokenType TokenType
		status    int
		wantHint  bool
	}{
		{name: "scoped 401", tokenType: TokenTypeScoped, status: http.StatusUnauthorized, wantHint: true},
		{name: "scoped 403", tokenType: TokenTypeScoped, status: http.StatusForbidden, wantHint: true},
		{name: "scoped 404", tokenType: TokenTypeScoped, status: http.StatusNotFound},
		{name: "classic 403", tokenType: TokenTypeClassic, status: http.StatusForbidden},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			api := &recorder{respond: func(*http.Request) (int, string) {
				return tt.status, `{"errorMessages":["from jira"]}`
			}}
			var c *Client
			if tt.tokenType == TokenTypeScoped {
				c, _ = newScopedClient(t, api, nil)
			} else {
				srv := httptest.NewServer(api)
				defer srv.Close()
				c = newTestClient(t, srv.URL)
			}

			_, err := c.GetMyself(context.Background())

			var apiErr *APIError
			require.ErrorAs(t, err, &apiErr)
			assert.Equal(t, tt.status, apiErr.StatusCode)
			assert.Contains(t, err.Error(), "from jira")
			if tt.wantHint {
				assert.Contains(t, err.Error(), scopedAuthHint)
			} else {
				assert.NotContains(t, err.Error(), scopedAuthHint)
			}
		})
	}
}

func TestClient_TokenNeverLogged(t *testing.T) {
	const secret = "super-secret-token"
	encoded := base64.StdEncoding.EncodeToString([]byte(testEmail + ":" + secret))

	tests := []struct {
		name    string
		status  int
		tokens  TokenSource
		wantErr bool
	}{
		{name: "successful request", status: http.StatusOK, tokens: NewStaticToken(secret)},
		{name: "401", status: http.StatusUnauthorized, tokens: NewStaticToken(secret), wantErr: true},
		{
			name: "failed command", status: http.StatusOK, wantErr: true,
			tokens: NewCommandToken("sh", "-c", "echo "+secret+"; echo denied >&2; exit 1"),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var logged bytes.Buffer
			log.SetOutput(&logged)
			t.Cleanup(func() { log.SetOutput(nil) })

			gateway := &recorder{respond: func(*http.Request) (int, string) { return tt.status, "{}" }}
			c, _ := newScopedClient(t, gateway, func(cfg *Config) {
				cfg.APIToken = ""
				cfg.TokenSource = tt.tokens
			})

			_, err := c.GetMyself(context.Background())

			output := logged.String()
			if tt.wantErr {
				require.Error(t, err)
				output += err.Error()
			} else {
				require.NoError(t, err)
			}
			assert.NotContains(t, output, secret)
			assert.NotContains(t, output, encoded)
		})
	}
}

func TestClient_OnFirstSuccessRunsOnce(t *testing.T) {
	var calls atomic.Int32
	called := make(chan struct{}, 4)
	fail := atomic.Bool{}
	fail.Store(true)
	gateway := &recorder{respond: func(*http.Request) (int, string) {
		if fail.Load() {
			return http.StatusNotFound, "{}"
		}
		return http.StatusOK, "{}"
	}}
	c, _ := newScopedClient(t, gateway, func(cfg *Config) {
		cfg.OnFirstSuccess = func() {
			calls.Add(1)
			called <- struct{}{}
		}
	})
	ctx := context.Background()

	_, err := c.GetMyself(ctx)
	require.Error(t, err)
	assert.Zero(t, calls.Load(), "a failed request is not a success")

	fail.Store(false)
	for range 3 {
		_, err = c.GetMyself(ctx)
		require.NoError(t, err)
	}

	select {
	case <-called:
	case <-time.After(2 * time.Second):
		require.Fail(t, "OnFirstSuccess was not called")
	}
	assert.Never(t, func() bool { return calls.Load() > 1 }, 50*time.Millisecond, 5*time.Millisecond)
}

func TestGetConfluenceAppID_Scoped(t *testing.T) {
	const manifestPath = "/wiki/rest/applinks/1.0/manifest"

	tests := []struct {
		name           string
		manifestStatus int
		manifestBody   string
		want           string
	}{
		{name: "manifest id", manifestStatus: http.StatusOK, manifestBody: `{"id":"app-1"}`, want: "app-1"},
		{name: "cloudId when the manifest is refused", manifestStatus: http.StatusUnauthorized, want: testCloudID},
		{name: "cloudId when the manifest has no id", manifestStatus: http.StatusOK, manifestBody: `{}`, want: testCloudID},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gateway := &recorder{}
			c, site := newScopedClient(t, gateway, nil)
			site.respond = func(r *http.Request) (int, string) {
				if r.URL.Path == manifestPath {
					return tt.manifestStatus, tt.manifestBody
				}
				return http.StatusOK, `{"cloudId":"` + testCloudID + `"}`
			}

			got, err := c.GetConfluenceAppID(context.Background())

			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
			assert.Empty(t, gateway.all(), "the gateway does not serve the manifest")
			for _, r := range site.all() {
				assert.Empty(t, r.auth, "no credentials go to %s", r.path)
			}
		})
	}
}

func TestGetAttachmentBody_Scoped(t *testing.T) {
	gateway := &recorder{respond: func(*http.Request) (int, string) { return http.StatusOK, "file body" }}
	c, _ := newScopedClient(t, gateway, nil)

	body, err := c.GetAttachmentBody(context.Background(), "10001", 1024)

	require.NoError(t, err)
	assert.Equal(t, "file body", string(body))
	got := gateway.all()
	require.Len(t, got, 1)
	assert.Equal(t, "/ex/jira/"+testCloudID+"/rest/api/3/attachment/content/10001", got[0].path)
}

func TestTransport_TokenErrorStopsTheRequest(t *testing.T) {
	gateway := &recorder{}
	c, _ := newScopedClient(t, gateway, func(cfg *Config) {
		cfg.APIToken = ""
		cfg.TokenSource = NewCommandToken("sh", "-c", "exit 7")
	})

	_, err := c.GetMyself(context.Background())

	require.Error(t, err)
	assert.Contains(t, err.Error(), "exit status 7")
	var apiErr *APIError
	assert.False(t, errors.As(err, &apiErr))
	assert.Empty(t, gateway.all())
}
