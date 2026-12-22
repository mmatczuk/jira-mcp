package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	gojira "github.com/andygrunwald/go-jira"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStartupCache(t *testing.T) {
	const (
		siteURL = "https://example.atlassian.net"
		email   = "me@example.com"
	)
	user := &gojira.User{AccountID: "acc-1", DisplayName: "Test User", EmailAddress: email}
	var projects gojira.ProjectList
	require.NoError(t, json.Unmarshal(
		[]byte(`[{"id":"1","key":"AAA","name":"Alpha","self":"https://x"},{"id":"2","key":"BBB","name":"Beta"}]`),
		&projects,
	))

	tests := []struct {
		name      string
		readURL   string
		readEmail string
		corrupt   bool
		skipSave  bool
		wantHit   bool
	}{
		{name: "same site and email returns the saved entry", readURL: siteURL, readEmail: email, wantHit: true},
		{name: "different site returns nothing", readURL: "https://other.atlassian.net", readEmail: email},
		{name: "different email returns nothing", readURL: siteURL, readEmail: "other@example.com"},
		{name: "missing file returns nothing", readURL: siteURL, readEmail: email, skipSave: true},
		{name: "corrupt file returns nothing", readURL: siteURL, readEmail: email, corrupt: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "nested", "cache")
			if !tt.skipSave {
				require.NoError(t, saveStartupCache(dir, siteURL, email, user, &projects))
			}
			if tt.corrupt {
				require.NoError(t, os.WriteFile(filepath.Join(dir, startupCacheFile), []byte("{not json"), 0o600))
			}

			gotUser, gotProjects := loadStartupCache(dir, tt.readURL, tt.readEmail)

			if !tt.wantHit {
				assert.Nil(t, gotUser)
				assert.Nil(t, gotProjects)
				return
			}
			require.NotNil(t, gotUser)
			assert.Equal(t, "acc-1", gotUser.AccountID)
			assert.Equal(t, "Test User", gotUser.DisplayName)
			require.NotNil(t, gotProjects)
			require.Len(t, *gotProjects, 2)
			assert.Equal(t, "AAA", (*gotProjects)[0].Key)
			assert.Equal(t, "Alpha", (*gotProjects)[0].Name)
			assert.Equal(t, "BBB", (*gotProjects)[1].Key)
		})
	}

	t.Run("the file holds names and ids only", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, saveStartupCache(dir, siteURL, email, user, &projects))

		b, err := os.ReadFile(filepath.Join(dir, startupCacheFile))
		require.NoError(t, err)
		assert.JSONEq(t, `{
			"url":"https://example.atlassian.net","email":"me@example.com",
			"accountId":"acc-1","displayName":"Test User",
			"projects":[{"key":"AAA","name":"Alpha"},{"key":"BBB","name":"Beta"}]
		}`, string(b))
	})
}
