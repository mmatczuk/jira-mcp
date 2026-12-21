package jira

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newShellToken(script string) *commandToken {
	return newCommandToken("sh", "-c", script)
}

// countingScript prints token and appends one line to the returned file per run.
func countingScript(t *testing.T, token string) (script, runsFile string) {
	t.Helper()
	runsFile = filepath.Join(t.TempDir(), "runs")
	return "echo run >> '" + runsFile + "'; echo '" + token + "'", runsFile
}

func runCount(t *testing.T, runsFile string) int {
	t.Helper()
	b, err := os.ReadFile(runsFile)
	require.NoError(t, err)
	return strings.Count(string(b), "\n")
}

func TestStaticToken_ReturnsValue(t *testing.T) {
	src := NewStaticToken("abc")
	src.Invalidate()
	got, err := src.Token(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "abc", got)
}

func TestCommandToken(t *testing.T) {
	ctx := context.Background()

	t.Run("trims the command output", func(t *testing.T) {
		got, err := newShellToken("printf '  tok-1 \\n\\n'").Token(ctx)
		require.NoError(t, err)
		assert.Equal(t, "tok-1", got)
	})

	t.Run("runs the command once for concurrent calls", func(t *testing.T) {
		script, runsFile := countingScript(t, "tok-2")
		src := newShellToken(script)

		var wg sync.WaitGroup
		for range 20 {
			wg.Go(func() {
				got, err := src.Token(ctx)
				assert.NoError(t, err)
				assert.Equal(t, "tok-2", got)
			})
		}
		wg.Wait()

		assert.Equal(t, 1, runCount(t, runsFile))
	})

	t.Run("runs the command again after Invalidate", func(t *testing.T) {
		script, runsFile := countingScript(t, "tok-3")
		src := newShellToken(script)

		_, err := src.Token(ctx)
		require.NoError(t, err)
		src.Invalidate()
		_, err = src.Token(ctx)
		require.NoError(t, err)

		assert.Equal(t, 2, runCount(t, runsFile))
	})

	t.Run("failed command reports exit code and stderr but not stdout", func(t *testing.T) {
		_, err := newShellToken("echo secret-on-stdout; echo locked >&2; exit 3").Token(ctx)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "exit status 3")
		assert.Contains(t, err.Error(), "locked")
		assert.NotContains(t, err.Error(), "secret-on-stdout")
	})

	t.Run("empty output is an error and is not kept", func(t *testing.T) {
		src := newShellToken("true")
		_, err := src.Token(ctx)
		require.Error(t, err)
		_, err = src.Token(ctx)
		require.Error(t, err)
	})

	t.Run("command longer than the limit times out", func(t *testing.T) {
		src := newShellToken("exec sleep 5")
		src.timeout = 50 * time.Millisecond

		start := time.Now()
		_, err := src.Token(ctx)

		require.Error(t, err)
		assert.Contains(t, err.Error(), "timed out")
		assert.Less(t, time.Since(start), 3*time.Second)
	})
}

func TestKeychainToken_BuildsSecurityCommand(t *testing.T) {
	src, ok := NewKeychainToken("me@example.com").(*commandToken)
	require.True(t, ok)
	assert.Equal(t,
		[]string{"security", "find-generic-password", "-s", "jira-mcp", "-a", "me@example.com", "-w"},
		src.argv,
	)
}

func TestKeychainToken_FailureNamesTheOtherSources(t *testing.T) {
	src := newCommandToken("sh", "-c", "exit 44")
	src.failureHint = keychainFailureHint

	_, err := src.Token(context.Background())

	require.Error(t, err)
	assert.Contains(t, err.Error(), "JIRA_API_TOKEN")
	assert.Contains(t, err.Error(), "JIRA_API_TOKEN_CMD")
	assert.Contains(t, err.Error(), "security add-generic-password")
}
