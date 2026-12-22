package jira

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"time"
)

const (
	keychainService     = "jira-mcp"
	tokenCommandTimeout = 60 * time.Second
	// A killed shell can leave a child holding the output pipe open.
	tokenCommandWaitDelay = time.Second

	keychainFailureHint = "no API token in the macOS Keychain: set JIRA_API_TOKEN or JIRA_API_TOKEN_CMD, " +
		"or copy the token and store it with: security add-generic-password -U -s " + keychainService +
		` -a <email> -w "$(pbpaste)"`
)

// TokenSource supplies the API token for each request.
type TokenSource interface {
	Token(ctx context.Context) (string, error)
	// Invalidate discards a held token so the next Token call fetches it again.
	Invalidate()
}

type staticToken string

// NewStaticToken returns a TokenSource for a token that is already known.
func NewStaticToken(value string) TokenSource { return staticToken(value) }

func (s staticToken) Token(context.Context) (string, error) { return string(s), nil }

func (staticToken) Invalidate() {}

type commandToken struct {
	argv    []string
	timeout time.Duration
	// failureHint, if set, is added to the error when the command fails.
	failureHint string

	mu    sync.Mutex
	token string
}

// NewCommandToken returns a TokenSource that runs argv on first use and reads
// the token from its stdout.
func NewCommandToken(argv ...string) TokenSource { return newCommandToken(argv...) }

// NewKeychainToken returns a TokenSource that reads the token from the macOS
// Keychain item for the given account.
func NewKeychainToken(email string) TokenSource {
	src := newCommandToken("security", "find-generic-password", "-s", keychainService, "-a", email, "-w")
	src.failureHint = keychainFailureHint
	return src
}

func newCommandToken(argv ...string) *commandToken {
	return &commandToken{argv: argv, timeout: tokenCommandTimeout}
}

func (c *commandToken) Token(ctx context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.token != "" {
		return c.token, nil
	}
	token, err := c.run(ctx)
	if err != nil {
		return "", err
	}
	c.token = token
	return token, nil
}

func (c *commandToken) Invalidate() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.token = ""
}

// run never puts the command's stdout in an error: stdout is the token.
func (c *commandToken) run(ctx context.Context) (string, error) {
	if len(c.argv) == 0 {
		return "", errors.New("token command is empty")
	}
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, c.argv[0], c.argv[1:]...)
	cmd.WaitDelay = tokenCommandWaitDelay
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	out, err := cmd.Output()
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return "", fmt.Errorf("token command timed out after %s", c.timeout)
	}
	if err != nil {
		err = fmt.Errorf("token command failed: %w: %s", err, strings.TrimSpace(stderr.String()))
		if c.failureHint != "" {
			err = fmt.Errorf("%s (%w)", c.failureHint, err)
		}
		return "", err
	}
	token := strings.TrimSpace(string(out))
	if token == "" {
		return "", errors.New("token command printed no token")
	}
	return token, nil
}
