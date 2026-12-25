package artifactwatch

import (
	"cmp"
	"fmt"
	"strconv"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
)

// What a to-do's delivery gate reads before it may be accepted: its linked issues.

var githubIssueURL = lazyre.New(`https://github\.com/([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)/issues/([1-9][0-9]*)\b`)

// GitHubIssue is the repository ("owner/name") and number of a github.com issue link.
func GitHubIssue(url string) (repo string, number int, ok bool) {
	m := githubIssueURL.FindStringSubmatch(url)
	if m == nil {
		return "", 0, false
	}
	number, _ = strconv.Atoi(m[2])
	return m[1], number, true
}

// IssueStillOpen refuses accepting task while its linked issue at url is still in state (open when unknown).
func IssueStillOpen(task, url, state string) error {
	st := cmp.Or(strings.TrimSpace(state), "open")
	return fmt.Errorf("task %s is not accepted: linked issue %s is still %s, and the delivery gate keeps "+
		"tasks open until linked issues are closed. Keep it open: wait for the issue to close (or "+
		"close the issue once verified), send what is missing to its agent (rework / agent_send), or close it as unwanted "+
		"if the work is dropped. If nothing could be delivered at all, close it as cannot", task, url, st)
}
