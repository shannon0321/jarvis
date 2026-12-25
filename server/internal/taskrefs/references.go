package taskrefs

import (
	"cmp"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
)

var (
	taskURL = lazyre.New(`https?://[^\s<>"\x60]+`)
	// repoRef: owner/repo#N written out, as GitHub shows a cross-repository reference.
	repoRef = lazyre.New(`(?:^|[^\w./-])([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)#([1-9][0-9]*)\b`)
	// bareRef: a bare #N (not an anchor in a URL, not part of a word or of owner/repo#N).
	bareRef = lazyre.New(`(?:^|[^\w./#&-])#([1-9][0-9]*)\b`)
	// closesRef: a pull request's own words that it closes an issue of its repository (GitHub's closing keywords).
	closesRef = lazyre.New(`(?i)\b(?:close[sd]?|fix(?:e[sd])?|resolve[sd]?)\s*:?\s+(?:https://github\.com/([\w.-]+/[\w.-]+)/issues/|([\w.-]+/[\w.-]+)?#)([1-9][0-9]*)\b`)
)

// URLs extracts the addresses found in reports and issue text.
func URLs(text string) []string { return taskURL.FindAllString(text, -1) }

func trimURL(raw string) string {
	return strings.TrimRight(raw, ".,;:!?)]}，。；：！）》」』") // i18n-ignore: URL punctuation
}

// githubRef is the ref of number n in GitHub repository repo (owner/repo): GitHub numbers issues and pull requests in
// one sequence, so the kind is left out and an issue's link and a bare #N meet a PR's.
func githubRef(repo string, n uint64) string {
	return "github.com/" + strings.ToLower(repo) + "#" + strconv.FormatUint(n, 10)
}

// taskRefs keeps the host, repository, PR/issue kind and number of every link in text (on github.com without the
// kind: one number is one thing there), and every owner/repo#N. Comment fragments and queries do not change the task.
// A bare #N is not here: it names nothing without a repository (bareRefs).
func taskRefs(text string) []string {
	var refs []string
	for _, raw := range URLs(text) {
		u, err := url.Parse(trimURL(raw))
		if err != nil || u.Host == "" || u.User != nil {
			continue
		}
		parts := strings.Split(strings.Trim(u.EscapedPath(), "/"), "/")
		if len(parts) != 4 || parts[0] == "" || parts[1] == "" || parts[2] != "pull" && parts[2] != "issues" {
			continue
		}
		n, err := strconv.ParseUint(parts[3], 10, 64)
		if err != nil || n == 0 {
			continue
		}
		if strings.EqualFold(u.Hostname(), "github.com") {
			refs = append(refs, githubRef(parts[0]+"/"+parts[1], n))
			continue
		}
		refs = append(refs, strings.ToLower(u.Host)+"/"+strings.Join(parts[:3], "/")+"/"+strconv.FormatUint(n, 10))
	}
	for _, m := range repoRef.FindAllStringSubmatch(text, -1) {
		if n, err := strconv.ParseUint(m[2], 10, 64); err == nil {
			refs = append(refs, githubRef(m[1], n))
		}
	}
	return refs
}

// bareRefs are the bare #N of text.
func bareRefs(text string) []uint64 {
	var out []uint64
	for _, m := range bareRef.FindAllStringSubmatch(text, -1) {
		if n, err := strconv.ParseUint(m[1], 10, 64); err == nil && !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}

// repoChar: a character that can be part of an owner or repository name.
func repoChar(r byte) bool {
	return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '.' || r == '-'
}

// namesRepo: lower-case text names owner/repo as a whole (not owner/repo-other, not another-owner/repo).
func namesRepo(text, repo string) bool {
	for i := 0; ; {
		j := strings.Index(text[i:], repo)
		if j < 0 {
			return false
		}
		start, end := i+j, i+j+len(repo)
		if (start == 0 || !repoChar(text[start-1])) && (end == len(text) || !repoChar(text[end]) || text[end] == '.' && (end+1 == len(text) || !repoChar(text[end+1]))) {
			return true
		}
		i = start + 1
	}
}

// dirOfRepo: path has a directory named after the repository (name, or name-something for a worktree of it).
func dirOfRepo(path, name string) bool {
	for _, seg := range strings.Split(strings.ToLower(path), "/") {
		if seg == name || strings.HasPrefix(seg, name+"-") {
			return true
		}
	}
	return false
}

// TaskReference is the part of an open to-do that can identify repository work.
type TaskReference struct {
	ID, Title, Notes, PullRequest, InboxItem string
	EarlierPullRequests                      []string
	WorkDirectories                          []string
}

func (t TaskReference) text() string {
	return t.PullRequest + "\n" + strings.Join(t.EarlierPullRequests, "\n") + "\n" + t.Title + "\n" + t.Notes
}

func (t TaskReference) NamesRepository(repo string) bool {
	if namesRepo(strings.ToLower(t.text()), repo) {
		return true
	}
	name := repo[strings.IndexByte(repo, '/')+1:]
	return slices.ContainsFunc(t.WorkDirectories, func(dir string) bool { return dirOfRepo(dir, name) })
}

// IssueReference is what an issue or pull request says about related work.
type IssueReference struct {
	Title, Preview, Context string
	Address, Repository     string
	Number                  uint64
}

// ReferenceIndex records the exact references and repository-scoped numbers in open tasks.
type ReferenceIndex struct {
	byRef map[string][]string
	bare  map[uint64][]string
	tasks map[string]TaskReference
}

func IndexTasks(tasks []TaskReference) ReferenceIndex {
	x := ReferenceIndex{byRef: map[string][]string{}, bare: map[uint64][]string{}, tasks: map[string]TaskReference{}}
	for _, t := range tasks {
		x.tasks[t.ID] = t
		for _, ref := range taskRefs(t.text()) {
			if !slices.Contains(x.byRef[ref], t.ID) {
				x.byRef[ref] = append(x.byRef[ref], t.ID)
			}
		}
		for _, n := range bareRefs(t.Title + "\n" + t.Notes) {
			x.bare[n] = append(x.bare[n], t.ID)
		}
	}
	return x
}

func (x ReferenceIndex) Task(id string) (TaskReference, bool) {
	t, ok := x.tasks[id]
	return t, ok
}

// tasksOf treats a bare #N as a reference only within the task's own repository.
func (x ReferenceIndex) tasksOf(ref, repo string, n uint64) []string {
	ids := slices.Clone(x.byRef[ref])
	if repo != "" && n != 0 {
		for _, id := range x.bare[n] {
			if !slices.Contains(ids, id) && x.tasks[id].NamesRepository(repo) {
				ids = append(ids, id)
			}
		}
	}
	return ids
}

// Match returns the unique open task named by an item. When its own references
// name none, the same-repository pull requests that close its issue can name one.
func (x ReferenceIndex) Match(it IssueReference, closes Closures) string {
	found := map[string]bool{}
	note := func(ids []string) {
		for _, id := range ids {
			found[id] = true
		}
	}
	for _, ref := range taskRefs(it.Title + " " + it.Preview + " " + it.Context + " " + it.Address) {
		note(x.tasksOf(ref, "", 0))
	}
	if it.Repository != "" && it.Number != 0 {
		ref := githubRef(it.Repository, it.Number)
		note(x.tasksOf(ref, it.Repository, it.Number))
		if len(found) == 0 {
			for _, pr := range closes[ref] {
				note(x.tasksOf(githubRef(it.Repository, pr), it.Repository, pr))
			}
		}
	}
	if len(found) != 1 {
		return ""
	}
	for id := range found {
		return id
	}
	return ""
}

// Closures indexes same-repository issues closed by each GitHub pull request.
type Closures map[string][]uint64

func (out Closures) Note(it IssueReference) {
	if it.Number == 0 || !strings.Contains(it.Address, "/pull/") {
		return
	}
	for _, m := range closesRef.FindAllStringSubmatch(it.Title+"\n"+it.Preview+"\n"+it.Context, -1) {
		if repo := cmp.Or(m[1], m[2], it.Repository); !strings.EqualFold(repo, it.Repository) {
			continue
		}
		n, err := strconv.ParseUint(m[3], 10, 64)
		if err != nil || n == it.Number {
			continue
		}
		ref := githubRef(it.Repository, n)
		if !slices.Contains(out[ref], it.Number) {
			out[ref] = append(out[ref], it.Number)
		}
	}
}
