package github

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
)

// failedLogs is how many failed jobs' logs are read.
const failedLogs = 3

var repoName = lazyre.New(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)

// validRepo is "owner/name" and nothing that changes the API path ("..").
func validRepo(r string) bool {
	owner, name, _ := strings.Cut(r, "/")
	return repoName.MatchString(r) && owner != "." && owner != ".." && name != "." && name != ".."
}

// ValidRepo reports whether r is a safe GitHub owner/name pair.
func ValidRepo(r string) bool { return validRepo(r) }

type user struct {
	Login string `json:"login"`
	Type  string `json:"type"` // User | Bot
}

func (u user) String() string {
	if u.Login == "" {
		return "(deleted user)"
	}
	return u.Login
}

type comment struct {
	User      user      `json:"user"`
	Body      string    `json:"body"`
	CreatedAt time.Time `json:"created_at"`
	// reviews
	State       string    `json:"state"`
	SubmittedAt time.Time `json:"submitted_at"`
}

// remark is a comment or a review with its id and link.
type remark struct {
	ID      int64  `json:"id"`
	HTMLURL string `json:"html_url"`
	comment
}

func logins(us []user) string {
	names := make([]string, len(us))
	for i, u := range us {
		names[i] = u.String()
	}
	return strings.Join(names, ", ")
}

// who is a commenter, with bots marked.
func who(u user) string {
	if u.Type == "Bot" || strings.HasSuffix(u.Login, "[bot]") {
		return u.String() + " (bot)"
	}
	return u.String()
}

func day(t time.Time) string {
	if t.IsZero() {
		return "?"
	}
	return t.UTC().Format("2006-01-02 15:04Z")
}

// cut keeps the first n bytes of s (at a rune boundary), saying how much is left out; empty s is none.
func cut(s string, n int, none string) string {
	if s == "" {
		return none
	}
	if len(s) <= n {
		return s
	}
	i := n
	for i > 0 && !utf8.RuneStart(s[i]) {
		i--
	}
	return s[:i] + fmt.Sprintf("\n[… %d more characters cut]", utf8.RuneCountInString(s[i:]))
}

// tail keeps the last n bytes of s, from a line start.
func tail(s string, n int) string {
	s = strings.TrimRight(s, "\n")
	if len(s) <= n {
		return s
	}
	s = s[len(s)-n:]
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[i+1:]
	}
	return "[…]\n" + s
}
