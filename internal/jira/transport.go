package jira

import (
	"context"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"
)

// authTransport sets the Basic header from a TokenSource on each request. For
// a scoped token it also sends requests for the site to the Atlassian gateway,
// so go-jira can keep the site URL as its base URL.
type authTransport struct {
	base       http.RoundTripper
	site       *url.URL
	gatewayURL string
	tokenType  TokenType
	email      string
	tokens     TokenSource

	onFirstSuccess func()
	firstSuccess   sync.Once

	mu      sync.Mutex
	apiBase *url.URL
}

func (t *authTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())

	if t.tokenType == TokenTypeScoped && req.URL.Host == t.site.Host {
		apiBase, err := t.resolvedAPIBase(req.Context())
		if err != nil {
			return nil, err
		}
		t.sendToGateway(req, apiBase)
	}

	token, err := t.tokens.Token(req.Context())
	if err != nil {
		return nil, err
	}
	req.SetBasicAuth(t.email, token)

	resp, err := t.base.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		t.tokens.Invalidate()
	case resp.StatusCode < http.StatusBadRequest && t.onFirstSuccess != nil:
		t.firstSuccess.Do(func() { go t.onFirstSuccess() })
	}
	return resp, nil
}

// cloudID returns the site's cloudId, which ends the gateway path of a scoped token.
func (t *authTransport) cloudID(ctx context.Context) (string, error) {
	apiBase, err := t.resolvedAPIBase(ctx)
	if err != nil {
		return "", err
	}
	return path.Base(apiBase.Path), nil
}

func (t *authTransport) resolvedAPIBase(ctx context.Context) (*url.URL, error) {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.apiBase != nil {
		return t.apiBase, nil
	}
	siteURL := strings.TrimSuffix(t.site.String(), "/")
	raw, err := resolveAPIBase(ctx, t.base.RoundTrip, siteURL, t.gatewayURL, t.tokenType)
	if err != nil {
		return nil, err
	}
	apiBase, err := url.Parse(raw)
	if err != nil {
		return nil, err
	}
	t.apiBase = apiBase
	return apiBase, nil
}

func (t *authTransport) sendToGateway(req *http.Request, apiBase *url.URL) {
	sitePath := strings.TrimSuffix(t.site.Path, "/")
	if req.URL.RawPath != "" {
		req.URL.RawPath = apiBase.Path + strings.TrimPrefix(req.URL.RawPath, sitePath)
	}
	req.URL.Path = apiBase.Path + strings.TrimPrefix(req.URL.Path, sitePath)
	req.URL.Scheme = apiBase.Scheme
	req.URL.Host = apiBase.Host
	req.Host = ""
}
