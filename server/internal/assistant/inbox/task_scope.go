package inbox

import (
	"strings"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
)

var inboxRepoThread = lazyre.New(`^([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)#[0-9]+$`)

// Repository reads the repository tag or GitHub thread of an inbox item.
func Repository(it *InboxItem) string {
	c := it.Connector
	if c == nil {
		return ""
	}
	var repo string
	for _, tag := range c.Tags {
		if v := strings.TrimSpace(tag.Value); tag.Key == "repo" && strings.Count(v, "/") == 1 && !strings.HasPrefix(v, "/") && !strings.HasSuffix(v, "/") {
			repo = strings.ToLower(v)
		}
	}
	if repo == "" && it.Source == "github" {
		if m := inboxRepoThread.FindStringSubmatch(strings.TrimSpace(c.Thread)); m != nil {
			return strings.ToLower(m[1])
		}
	}
	return repo
}
