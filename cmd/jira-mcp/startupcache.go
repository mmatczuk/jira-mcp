package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	gojira "github.com/andygrunwald/go-jira"
)

const (
	startupCacheDirName = "jira-mcp"
	startupCacheFile    = "startup.json"
	startupCacheTimeout = 30 * time.Second
)

// startupCache holds no secret: it lets a server that reads its token lazily
// name the current user and the projects in its instructions before the first
// request.
type startupCache struct {
	URL         string          `json:"url"`
	Email       string          `json:"email"`
	AccountID   string          `json:"accountId"`
	DisplayName string          `json:"displayName"`
	Projects    []cachedProject `json:"projects"`
}

type cachedProject struct {
	Key  string `json:"key"`
	Name string `json:"name"`
}

func startupCacheDir() (string, error) {
	base, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, startupCacheDirName), nil
}

// loadStartupCache returns nils unless the file holds an entry for this site and email.
func loadStartupCache(dir, siteURL, email string) (*gojira.User, *gojira.ProjectList) {
	b, err := os.ReadFile(filepath.Join(dir, startupCacheFile))
	if err != nil {
		return nil, nil
	}
	var c startupCache
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, nil
	}
	if c.URL != siteURL || c.Email != email || c.AccountID == "" {
		return nil, nil
	}
	// ProjectList is a slice of an unnamed struct, so it is filled through JSON.
	projectsJSON, err := json.Marshal(c.Projects)
	if err != nil {
		return nil, nil
	}
	var projects gojira.ProjectList
	if err := json.Unmarshal(projectsJSON, &projects); err != nil {
		return nil, nil
	}
	return &gojira.User{AccountID: c.AccountID, DisplayName: c.DisplayName}, &projects
}

func saveStartupCache(dir, siteURL, email string, user *gojira.User, projects *gojira.ProjectList) error {
	c := startupCache{URL: siteURL, Email: email, AccountID: user.AccountID, DisplayName: user.DisplayName}
	if projects != nil {
		for _, p := range *projects {
			c.Projects = append(c.Projects, cachedProject{Key: p.Key, Name: p.Name})
		}
	}
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, startupCacheFile), b, 0o600)
}
