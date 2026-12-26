package server

import (
	"net/http"
	"strconv"

	"github.com/google/go-github/v92/github"
)

// newGitHubClient creates the client used to poll the GitHub API.
func newGitHubClient(opts Opts) (*github.Client, error) {
	clientOpts := []github.ClientOptionsFunc{
		github.WithTransport(rateLimitTransport{next: http.DefaultTransport}),
	}
	// WithAuthToken rejects empty tokens; polling is disabled without one anyway.
	if opts.GitHubAPIToken != "" {
		clientOpts = append(clientOpts, github.WithAuthToken(opts.GitHubAPIToken))
	}
	if opts.GitHubAPIURL != "" {
		clientOpts = append(clientOpts, github.WithURLs(&opts.GitHubAPIURL, nil))
	}
	return github.NewClient(clientOpts...)
}

// rateLimitTransport exports the rate limit reported by every GitHub API response.
type rateLimitTransport struct {
	next http.RoundTripper
}

var _ http.RoundTripper = (*rateLimitTransport)(nil)

func (t rateLimitTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	res, err := t.next.RoundTrip(req)
	if err != nil {
		return res, err
	}
	// The header is absent when rate limiting is disabled, e.g. on GitHub Enterprise Server.
	if remaining, err := strconv.Atoi(res.Header.Get("X-RateLimit-Remaining")); err == nil {
		githubAPIRateLimitRemaining.WithLabelValues(res.Header.Get("X-RateLimit-Resource")).Set(float64(remaining))
	}
	return res, nil
}
