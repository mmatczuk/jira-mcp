package main

import (
	"maps"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mmatczuk/jira-mcp/internal/jira"
)

func TestLoadSettings(t *testing.T) {
	const (
		siteURL = "https://example.atlassian.net"
		email   = "me@example.com"
	)
	// with returns the two required variables plus extra; an empty value removes a variable.
	with := func(extra map[string]string) map[string]string {
		env := map[string]string{envURL: siteURL, envEmail: email}
		maps.Copy(env, extra)
		return env
	}

	tests := []struct {
		name       string
		env        map[string]string
		goos       string
		wantOrigin tokenOrigin
		wantLazy   bool
		wantType   jira.TokenType
		wantErr    string
	}{
		{
			name: "token variable gives the env source, read at startup",
			env:  with(map[string]string{envAPIToken: "tok"}), goos: "linux",
			wantOrigin: tokenFromEnv, wantType: jira.TokenTypeClassic,
		},
		{
			name: "token variable wins over the command",
			env:  with(map[string]string{envAPIToken: "tok", envAPITokenCmd: "echo tok"}), goos: "darwin",
			wantOrigin: tokenFromEnv, wantType: jira.TokenTypeClassic,
		},
		{
			name: "command alone gives the command source, read lazily",
			env:  with(map[string]string{envAPITokenCmd: "echo tok"}), goos: "darwin",
			wantOrigin: tokenFromCommand, wantLazy: true, wantType: jira.TokenTypeClassic,
		},
		{
			name: "no token setting on macOS falls back to the Keychain",
			env:  with(nil), goos: "darwin",
			wantOrigin: tokenFromKeychain, wantLazy: true, wantType: jira.TokenTypeClassic,
		},
		{
			name: "no token setting on Linux is an error",
			env:  with(nil), goos: "linux", wantErr: envAPIToken,
		},
		{
			name: "scoped token type is accepted",
			env:  with(map[string]string{envAPIToken: "tok", envTokenType: "scoped"}), goos: "linux",
			wantOrigin: tokenFromEnv, wantType: jira.TokenTypeScoped,
		},
		{
			name: "unknown token type is an error",
			env:  with(map[string]string{envAPIToken: "tok", envTokenType: "oauth"}), goos: "linux",
			wantErr: envTokenType,
		},
		{
			name: "missing URL is an error",
			env:  with(map[string]string{envURL: "", envAPIToken: "tok"}), goos: "linux", wantErr: envURL,
		},
		{
			name: "missing email is an error",
			env:  with(map[string]string{envEmail: "", envAPIToken: "tok"}), goos: "linux", wantErr: envEmail,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := loadSettings(func(k string) string { return tt.env[k] }, tt.goos)

			if tt.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, siteURL, got.url)
			assert.Equal(t, email, got.email)
			assert.Equal(t, tt.wantOrigin, got.origin)
			assert.Equal(t, tt.wantLazy, got.lazy())
			assert.Equal(t, tt.wantType, got.tokenType)
			assert.NotNil(t, got.tokens)
		})
	}
}
