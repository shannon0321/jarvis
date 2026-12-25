// Package taskurl reads a GitHub pull request or issue address as the one canonical form a to-do links it by. It takes plain
// text, keeps no state and imports neither the assistant root nor a sibling domain.
package taskurl

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// The kinds of address Normalize tells apart (the wire names of a forwarded item's match kind).
const (
	PullRequest = "pull_request"
	Issue       = "issue"
)

// validSegment reports whether a decoded GitHub owner or repository segment is safe and valid.
func validSegment(s string) bool {
	if s == "" || s == "." || s == ".." {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.' {
			continue
		}
		return false
	}
	return true
}

// Normalize normalizes a GitHub PR or Issue URL to canonical form:
// https://github.com/<owner>/<repo>/(pull|issues)/<num> (decoded and lowercased owner/repo, stripped query/fragment/trailing slash).
func Normalize(raw string) (canonical, kind string, ok bool) {
	trimmed := strings.TrimSpace(raw)
	trimmed = strings.TrimRight(trimmed, ".,;:!?)]}>\"'，。；：！）》」』") // i18n-ignore: URL punctuation, not displayed text
	u, err := url.Parse(trimmed)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil {
		return "", "", false
	}
	host := strings.ToLower(u.Hostname())
	if host != "github.com" && host != "www.github.com" {
		return "", "", false
	}
	rawParts := strings.Split(strings.Trim(u.EscapedPath(), "/"), "/")
	if len(rawParts) < 4 {
		return "", "", false
	}
	parts := make([]string, len(rawParts))
	for i, rawSeg := range rawParts {
		dec, err := url.PathUnescape(rawSeg)
		if err != nil || dec == "" || strings.ContainsAny(dec, "/\\\x00") {
			return "", "", false
		}
		parts[i] = dec
	}
	owner, repo := strings.ToLower(parts[0]), strings.ToLower(parts[1])
	if !validSegment(owner) || !validSegment(repo) {
		return "", "", false
	}
	seg := strings.ToLower(parts[2])
	n, err := strconv.ParseUint(parts[3], 10, 64)
	if err != nil || n == 0 {
		return "", "", false
	}
	switch seg {
	case "pull":
		if len(parts) > 4 {
			switch strings.ToLower(parts[4]) {
			case "files", "commits", "checks", "changes":
			default:
				return "", "", false
			}
		}
		return fmt.Sprintf("https://github.com/%s/%s/pull/%d", owner, repo, n), PullRequest, true
	case "issues":
		if len(parts) != 4 {
			return "", "", false
		}
		return fmt.Sprintf("https://github.com/%s/%s/issues/%d", owner, repo, n), Issue, true
	default:
		return "", "", false
	}
}
