package jira

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
)

// TokenType selects how the API token is accepted by Atlassian.
type TokenType string

const (
	// TokenTypeClassic is an API token without scopes, sent to the site URL.
	TokenTypeClassic TokenType = "classic"
	// TokenTypeScoped is an API token with scopes, sent to the Atlassian gateway.
	TokenTypeScoped TokenType = "scoped"
)

const (
	defaultGatewayURL = "https://api.atlassian.com"
	tenantInfoPath    = "/_edge/tenant_info"
	gatewayPathPrefix = "/ex/jira/"
)

// ParseTokenType converts a setting value. An empty value means classic.
func ParseTokenType(value string) (TokenType, error) {
	switch TokenType(value) {
	case "", TokenTypeClassic:
		return TokenTypeClassic, nil
	case TokenTypeScoped:
		return TokenTypeScoped, nil
	default:
		return "", fmt.Errorf("unknown token type %q: use %q or %q", value, TokenTypeClassic, TokenTypeScoped)
	}
}

// resolveAPIBase returns the URL that API paths are appended to. A scoped
// token needs the site's cloudId, which the site serves without authentication.
func resolveAPIBase(
	ctx context.Context,
	do func(*http.Request) (*http.Response, error),
	siteURL, gatewayURL string,
	tokenType TokenType,
) (string, error) {
	tokenType, err := ParseTokenType(string(tokenType))
	if err != nil {
		return "", err
	}
	if tokenType == TokenTypeClassic {
		return siteURL, nil
	}

	tenantInfoURL := siteURL + tenantInfoPath
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, tenantInfoURL, nil)
	if err != nil {
		return "", fmt.Errorf("creating request for %s: %w", tenantInfoURL, err)
	}
	resp, err := do(req)
	if err != nil {
		return "", fmt.Errorf("reading cloudId from %s: %w", tenantInfoURL, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("reading cloudId from %s: status %d", tenantInfoURL, resp.StatusCode)
	}
	var info struct {
		CloudID string `json:"cloudId"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		return "", fmt.Errorf("decoding cloudId from %s: %w", tenantInfoURL, err)
	}
	if info.CloudID == "" {
		return "", fmt.Errorf("no cloudId in the response from %s", tenantInfoURL)
	}
	return gatewayURL + gatewayPathPrefix + info.CloudID, nil
}
