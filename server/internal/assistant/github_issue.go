package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/githubread"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
)

type issueStateForge interface {
	IssueState(ctx context.Context, repo string, number int) (state string, err error)
}

type githubForge struct {
	base   string
	client *http.Client
	via    func(ctx context.Context, path string, out any) (bool, error)
}

var githubHTTP = &http.Client{Timeout: 15 * time.Second}

// githubGetter is the extensions' GitHub connector (extmgr.Manager.GitHubGet).
type githubGetter interface {
	GitHubGet(ctx context.Context, path string, out any) (bool, error)
}

// issueReader uses the GitHub connector when available.
func (s *Service) issueReader() issueStateForge {
	if s.issueForge != nil {
		return s.issueForge
	}
	g := githubForge{base: "https://api.github.com", client: githubHTTP}
	if c, ok := s.ext.(githubGetter); ok {
		g.via = c.GitHubGet
	}
	return g
}

var (
	errForgeNotFound      = githubread.ErrNotFound
	errForgeUnprocessable = githubread.ErrUnprocessable
	errGitHubUnconfigured = githubread.ErrUnconfigured
)

// connectorNotFound: the connector's error for a 404 or 422 ("GitHub GET <path>: 404 …").
var connectorNotFound = lazyre.New(`: (404|422)\b`)

func (g githubForge) get(ctx context.Context, path string, out any) error {
	if g.via != nil {
		if ok, err := g.via(ctx, path, out); ok {
			if err != nil {
				if m := connectorNotFound.FindStringSubmatch(err.Error()); m != nil {
					if m[1] == "422" {
						return errForgeUnprocessable
					}
					return errForgeNotFound
				}
			}
			return err
		}
	}
	token := ""
	if g.base == "https://api.github.com" {
		cli, err := githubread.HasCLI(ctx)
		if err != nil {
			return fmt.Errorf("GitHub CLI identification interrupted: %w", err)
		}
		if cli {
			return githubread.Get(ctx, path, out)
		}
		token = strings.TrimSpace(os.Getenv("GH_TOKEN"))
		if token == "" {
			token = strings.TrimSpace(os.Getenv("GITHUB_TOKEN"))
		}
		if token == "" {
			return fmt.Errorf("%w: authenticated GitHub CLI unavailable and no environment authorization (no anonymous fallback)", errGitHubUnconfigured)
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, g.base+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "persona-hub")
	client := g.client
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
		// Environment authorization is only for this host, never a redirected request.
		authenticated := *client
		authenticated.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		client = &authenticated
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("GitHub network error: %s", githubread.Diagnostic(err.Error()))
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotFound:
		// Preserve the diagnostic alongside the status class.
		return fmt.Errorf("%w: %w", errForgeNotFound, githubread.ResponseError(resp))
	case resp.StatusCode == http.StatusUnprocessableEntity:
		return fmt.Errorf("%w: %w", errForgeUnprocessable, githubread.ResponseError(resp))
	case resp.StatusCode != http.StatusOK:
		return githubread.ResponseError(resp)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(out)
}

func (g githubForge) IssueState(ctx context.Context, repo string, number int) (string, error) {
	var issue struct {
		State string `json:"state"`
	}
	if err := g.get(ctx, fmt.Sprintf("/repos/%s/issues/%d", repo, number), &issue); err != nil {
		return "", err
	}
	return strings.ToLower(strings.TrimSpace(issue.State)), nil
}
