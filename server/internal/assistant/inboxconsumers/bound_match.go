package inboxconsumers

// Which to-do an item belongs to: by the pull requests and issues it names (its source's links, a mail's Message-ID,
// its text, a GitHub thread's number), or by the link a GitHub discussion's item already has.

import (
	"fmt"
	"net/mail"
	"slices"
	"strconv"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/connectorwire"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/taskrefs"
	"github.com/shannon0321/jarvis/server/internal/taskurl"
)

var githubMailMessageID = lazyre.New(`(?i)([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)/(pull|issues)/([1-9][0-9]*)(?:[/+@]|$)`)

// boundMatch is the to-do an item goes to, and the address and kind it went by.
type boundMatch struct {
	todo      Todo
	url, kind string
}

// boundRouter resolves items against the open to-dos of one pass.
type boundRouter struct {
	links, comments bool // the switches (Todos.Switches)
	todos           map[string]Todo
	index           boundIndex
	current         func(string) (string, bool)
	owner           string
	ownMail         []string
}

// match is the to-do the item goes to. A to-do the item names binds it before the item's own link; a push never goes.
func (r *boundRouter) match(it assistantwire.InboxBoundItem) (boundMatch, bool) {
	if it.Event.IngestOrigin != assistantwire.InboxFromConnector {
		return boundMatch{}, false
	}
	if r.links && !ownItem(it, r.owner, r.ownMail) {
		if id, url, kind, ok := r.index.match(it); ok {
			return boundMatch{r.todos[id], url, kind}, true
		}
	}
	if r.comments && it.ThreadPage != "" && it.TodoID != "" {
		if id, ok := r.current(it.TodoID); ok && r.todos[id].Comments {
			if url, kind, ok := taskurl.Normalize(it.ThreadPage); ok {
				return boundMatch{r.todos[id], url, kind}, true
			}
		}
	}
	return boundMatch{}, false
}

// boundURLs are the pull request and issue addresses the item names, and the numbers of its GitHub thread.
func boundURLs(it assistantwire.InboxBoundItem) (prs, issues, numbers []string) {
	add := func(raw string) {
		url, kind, ok := taskurl.Normalize(raw)
		switch {
		case !ok:
		case kind == taskurl.PullRequest && !slices.Contains(prs, url):
			prs = append(prs, url)
		case kind == taskurl.Issue && !slices.Contains(issues, url):
			issues = append(issues, url)
		}
	}
	for _, raw := range it.Links {
		add(raw)
	}
	if it.Mail != nil {
		if m := githubMailMessageID.FindStringSubmatch(it.Mail.MessageID); m != nil {
			add(fmt.Sprintf("https://github.com/%s/%s/%s", m[1], strings.ToLower(m[2]), m[3]))
		}
	}
	for _, text := range []string{it.Title, it.Preview, it.Body, it.Context} {
		for _, raw := range taskrefs.URLs(text) {
			add(raw)
		}
	}
	if repo, num, ok := strings.Cut(it.Thread, "#"); ok {
		if n, err := strconv.ParseUint(num, 10, 64); err == nil && n > 0 {
			numbers = append(numbers, fmt.Sprintf("%s#%d", strings.ToLower(repo), n))
		}
	}
	return prs, issues, numbers
}

// boundIndex holds the open to-dos' pull request and issue addresses, and their repository#number.
type boundIndex struct {
	prs, issues, prNumbers, issueNumbers map[string][]string
}

func newBoundIndex(todos []Todo) boundIndex {
	x := boundIndex{map[string][]string{}, map[string][]string{}, map[string][]string{}, map[string][]string{}}
	add := func(m map[string][]string, key, id string) {
		if key != "" && !slices.Contains(m[key], id) {
			m[key] = append(m[key], id)
		}
	}
	for _, t := range todos {
		for _, raw := range t.URLs {
			url, kind, ok := taskurl.Normalize(raw)
			switch {
			case !ok:
			case kind == taskurl.PullRequest:
				add(x.prs, url, t.ID)
				add(x.prNumbers, repoNumber(url), t.ID)
			default:
				add(x.issues, url, t.ID)
				add(x.issueNumbers, repoNumber(url), t.ID)
			}
		}
	}
	return x
}

// repoNumber is "owner/repo#num" of a canonical pull request or issue address.
func repoNumber(canonical string) string {
	parts := strings.Split(strings.TrimPrefix(canonical, "https://github.com/"), "/")
	if len(parts) != 4 {
		return ""
	}
	return parts[0] + "/" + parts[1] + "#" + parts[3]
}

// numbered is a repository#number the item names, with the address it named it by ("" for its thread's).
type numbered struct{ number, url, kind string }

// match is the one open to-do bound to an address the item names: an exact pull request first, then an exact issue,
// then the number alone (GitHub numbers issues and pull requests together), pull request bindings first. Two to-dos
// bound at one step leave it unsent.
func (x boundIndex) match(it assistantwire.InboxBoundItem) (id, url, kind string, ok bool) {
	prs, issues, numbers := boundURLs(it)
	var named []numbered
	seen := map[string]bool{}
	add := func(c numbered) {
		if c.number != "" && !seen[c.number] {
			seen[c.number] = true
			named = append(named, c)
		}
	}
	exact := func(urls []string, table map[string][]string) (map[string]string, bool) {
		found := map[string]string{} // to-do → the first address that found it
		for _, u := range urls {
			for _, id := range table[u] {
				if _, ok := found[id]; !ok {
					found[id] = u
				}
			}
		}
		return found, len(found) > 0
	}
	for _, step := range []struct {
		urls  []string
		table map[string][]string
		kind  string
	}{{prs, x.prs, taskurl.PullRequest}, {issues, x.issues, taskurl.Issue}} {
		if found, any := exact(step.urls, step.table); any {
			if len(found) > 1 {
				return "", "", "", false
			}
			for id, u := range found {
				return id, u, step.kind, true
			}
		}
	}
	for _, u := range prs {
		add(numbered{repoNumber(u), u, taskurl.PullRequest})
	}
	for _, u := range issues {
		add(numbered{repoNumber(u), u, taskurl.Issue})
	}
	for _, n := range numbers {
		add(numbered{number: n})
	}
	for _, step := range []struct {
		table   map[string][]string
		kind    string
		segment string
	}{{x.prNumbers, taskurl.PullRequest, "pull"}, {x.issueNumbers, taskurl.Issue, "issues"}} {
		found := map[string]numbered{}
		for _, c := range named {
			if c.url == "" {
				repo, num, _ := strings.Cut(c.number, "#")
				c.url, c.kind = fmt.Sprintf("https://github.com/%s/%s/%s", repo, step.segment, num), step.kind
			}
			for _, id := range step.table[c.number] {
				if _, ok := found[id]; !ok {
					found[id] = c
				}
			}
		}
		if len(found) > 1 {
			return "", "", "", false
		}
		for id, c := range found {
			return id, c.url, c.kind, true
		}
	}
	return "", "", "", false
}

// ownItem: the owner or Persona wrote it, so it is no news to an agent.
func ownItem(it assistantwire.InboxBoundItem, owner string, ownMail []string) bool {
	if it.Own {
		return true
	}
	for _, tag := range it.Tags {
		if strings.EqualFold(strings.TrimSpace(tag.Key), "self") && strings.EqualFold(strings.TrimSpace(tag.Value), "true") {
			return true
		}
	}
	names, mails := map[string]bool{}, map[string]bool{}
	addOwn := func(raw string) {
		switch n := identity(raw); {
		case n == "":
		case strings.Contains(n, "@"):
			mails[n] = true
		default:
			names[n] = true
		}
	}
	addOwn(owner)
	for _, m := range ownMail {
		addOwn(m)
	}
	if it.Mail != nil && strings.Contains(it.Account, "@") {
		addOwn(it.Account)
	}
	if len(names)+len(mails) == 0 {
		return false
	}
	own := func(raw string) bool {
		if raw = strings.TrimSpace(raw); raw == "" {
			return false
		}
		if a, err := mail.ParseAddress(raw); err == nil {
			if m := identity(a.Address); m != "" && mails[m] {
				return true
			}
			if n := identity(a.Name); n != "" && names[n] {
				return true
			}
		}
		switch n := identity(raw); {
		case n == "":
			return false
		case strings.Contains(n, "@"):
			return mails[n]
		default:
			return names[n]
		}
	}
	if own(it.Sender) || it.Mail != nil && (own(it.Mail.Author) || own(it.Mail.AuthorName)) {
		return true
	}
	return slices.ContainsFunc(it.Tags, func(tag connectorwire.Tag) bool {
		k := strings.ToLower(strings.TrimSpace(tag.Key))
		return (k == "sender" || k == "author") && own(tag.Value)
	})
}

func identity(raw string) string {
	s := strings.TrimPrefix(strings.TrimSpace(raw), "@")
	return strings.ToLower(strings.TrimSpace(strings.Trim(s, `"'<>`)))
}
