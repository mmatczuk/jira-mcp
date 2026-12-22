package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"runtime"
	"time"

	gojira "github.com/andygrunwald/go-jira"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mmatczuk/jira-mcp/internal/jira"
	"github.com/mmatczuk/jira-mcp/internal/jiramcp"
)

// Injected at build time via -ldflags.
var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

func main() {
	versionFlag := flag.Bool("version", false, "print version information and exit")
	flag.Parse()

	if *versionFlag {
		fmt.Printf("version: %s\ncommit:  %s\ndate:    %s\ngo:      %s\n", version, commit, date, runtime.Version())
		return
	}

	st, err := loadSettings(os.Getenv, runtime.GOOS)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	cfg := jira.Config{
		URL:         st.url,
		Email:       st.email,
		TokenSource: st.tokens,
		TokenType:   st.tokenType,
		MaxRetries:  3,
		BaseDelay:   time.Second,
	}
	var client *jira.Client
	if st.lazy() {
		cfg.OnFirstSuccess = func() { cacheStartupInfo(client, st) }
	}
	client, err = jira.New(cfg)
	if err != nil {
		log.Fatalf("Failed to create JIRA client: %v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	myself, projects, err := startupInfo(ctx, client, st)
	if err != nil {
		log.Fatalf("Failed to %v", err)
	}

	s := jiramcp.NewServer(client, myself, projects)
	if err := s.Run(ctx, &mcp.StdioTransport{}); err != nil {
		log.Fatalf("Server error: %v", err)
	}
}

// startupInfo asks Jira when the token is already known. A lazy token must not
// be read at startup, so the last cached user and projects (or nils) stand in.
func startupInfo(ctx context.Context, client *jira.Client, st settings) (*gojira.User, *gojira.ProjectList, error) {
	if !st.lazy() {
		return fetchStartupInfo(ctx, client)
	}
	dir, err := startupCacheDir()
	if err != nil {
		log.Printf("No startup cache: %v", err)
		return nil, nil, nil
	}
	user, projects := loadStartupCache(dir, st.url, st.email)
	return user, projects, nil
}

func fetchStartupInfo(ctx context.Context, client *jira.Client) (*gojira.User, *gojira.ProjectList, error) {
	myself, err := client.GetMyself(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("get current user: %w", err)
	}
	projects, err := client.GetAllProjects(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("list projects: %w", err)
	}
	return myself, projects, nil
}

func cacheStartupInfo(client *jira.Client, st settings) {
	ctx, cancel := context.WithTimeout(context.Background(), startupCacheTimeout)
	defer cancel()

	myself, projects, err := fetchStartupInfo(ctx, client)
	if err == nil {
		var dir string
		if dir, err = startupCacheDir(); err == nil {
			err = saveStartupCache(dir, st.url, st.email, myself, projects)
		}
	}
	if err != nil {
		log.Printf("Startup info not cached: %v", err)
	}
}
