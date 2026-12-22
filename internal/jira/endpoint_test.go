package jira

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResolveAPIBase(t *testing.T) {
	const gateway = "https://gateway.example"

	tests := []struct {
		name       string
		tokenType  TokenType
		status     int
		body       string
		wantSuffix string // appended to the gateway URL; "" means the site URL is expected
		wantCalls  int
		wantErr    string
	}{
		{name: "classic uses the site URL without a lookup", tokenType: TokenTypeClassic, wantCalls: 0},
		{name: "empty type means classic", tokenType: "", wantCalls: 0},
		{
			name: "scoped builds the gateway URL from the cloudId", tokenType: TokenTypeScoped,
			status: http.StatusOK, body: `{"cloudId":"abc-123"}`,
			wantSuffix: "/ex/jira/abc-123", wantCalls: 1,
		},
		{
			name: "scoped lookup failure names the tenant_info URL", tokenType: TokenTypeScoped,
			status: http.StatusInternalServerError, wantCalls: 1, wantErr: "/_edge/tenant_info",
		},
		{
			name: "scoped with an empty cloudId is an error", tokenType: TokenTypeScoped,
			status: http.StatusOK, body: `{"cloudId":""}`, wantCalls: 1, wantErr: "cloudId",
		},
		{name: "unknown type is an error", tokenType: "oauth", wantCalls: 0, wantErr: "oauth"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			calls := 0
			site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				assert.Equal(t, "/_edge/tenant_info", r.URL.Path)
				assert.Empty(t, r.Header.Get("Authorization"))
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			}))
			defer site.Close()

			got, err := resolveAPIBase(context.Background(), http.DefaultClient.Do, site.URL, gateway, tt.tokenType)

			assert.Equal(t, tt.wantCalls, calls)
			if tt.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantErr)
				return
			}
			require.NoError(t, err)
			if tt.wantSuffix == "" {
				assert.Equal(t, site.URL, got)
			} else {
				assert.Equal(t, gateway+tt.wantSuffix, got)
			}
		})
	}
}
