//go:build smoke

package main

import (
	"context"
	"os"
	"runtime"
	"testing"
	"time"

	gojira "github.com/andygrunwald/go-jira"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mmatczuk/jira-mcp/internal/jira"
)

const (
	envSmokeIssue      = "JIRA_SMOKE_ISSUE"
	envSmokeAttachment = "JIRA_SMOKE_ATTACHMENT_ID"

	smokeAttachmentCap = 5 << 20
)

// TestSmoke reads from a live Jira site with the same settings as the server.
// It writes nothing. Every subtest shares one client, so a token command or a
// Keychain read runs once.
//
//	JIRA_SMOKE_ISSUE=PROJ-1 go test -tags smoke -run TestSmoke -v ./cmd/jira-mcp/
func TestSmoke(t *testing.T) {
	if os.Getenv(envURL) == "" {
		t.Skipf("%s is not set", envURL)
	}
	st, err := loadSettings(os.Getenv, runtime.GOOS)
	require.NoError(t, err)
	client, err := jira.New(jira.Config{
		URL: st.url, Email: st.email, TokenSource: st.tokens, TokenType: st.tokenType,
	})
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	issueKey := os.Getenv(envSmokeIssue)

	t.Run("GetMyself", func(t *testing.T) {
		user, err := client.GetMyself(ctx)
		require.NoError(t, err)
		assert.NotEmpty(t, user.AccountID)
	})

	t.Run("GetAllProjects", func(t *testing.T) {
		projects, err := client.GetAllProjects(ctx)
		require.NoError(t, err)
		assert.NotEmpty(t, *projects)
	})

	t.Run("GetFields", func(t *testing.T) {
		fields, err := client.GetFields(ctx)
		require.NoError(t, err)
		assert.NotEmpty(t, fields)
	})

	t.Run("GetAllBoards", func(t *testing.T) {
		_, _, err := client.GetAllBoards(ctx, &gojira.BoardListOptions{})
		require.NoError(t, err)
	})

	t.Run("GetIssue", func(t *testing.T) {
		if issueKey == "" {
			t.Skipf("%s is not set", envSmokeIssue)
		}
		issue, _, err := client.GetIssue(ctx, issueKey, nil)
		require.NoError(t, err)
		assert.Equal(t, issueKey, issue.Key)
	})

	t.Run("SearchIssues", func(t *testing.T) {
		if issueKey == "" {
			t.Skipf("%s is not set", envSmokeIssue)
		}
		result, err := client.SearchIssues(ctx, "key = "+issueKey, &jira.SearchOptionsV3{MaxResults: 1})
		require.NoError(t, err)
		assert.Len(t, result.Issues, 1)
	})

	t.Run("GetTransitions", func(t *testing.T) {
		if issueKey == "" {
			t.Skipf("%s is not set", envSmokeIssue)
		}
		_, err := client.GetTransitions(ctx, issueKey)
		require.NoError(t, err)
	})

	t.Run("GetAttachmentBody", func(t *testing.T) {
		id := os.Getenv(envSmokeAttachment)
		if id == "" {
			t.Skipf("%s is not set", envSmokeAttachment)
		}
		body, err := client.GetAttachmentBody(ctx, id, smokeAttachmentCap)
		require.NoError(t, err)
		assert.NotEmpty(t, body)
	})
}
