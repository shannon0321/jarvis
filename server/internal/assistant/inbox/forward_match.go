package inbox

import (
	"fmt"
	"net/mail"
	"slices"
	"strconv"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/taskrefs"

	"github.com/shannon0321/jarvis/server/internal/connector"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
)

// ForwardMessage is one candidate's content and source identity at the beginning of a pass.
type ForwardMessage struct {
	ID, Last, Source, AccountName, Sender, Title, Preview, Body, Context string
	Mail                                                                 *ForwardMail
	Tags                                                                 []connector.Tag
	SourceURLs                                                           []string
	GitHubThread                                                         string
	SelfAuthored                                                         bool
	Prior                                                                *ForwardReceipt
}

type ForwardMail struct {
	MessageID, AuthorEmail, AuthorName string
}

// ForwardTask is an open task's explicit PR and issue bindings.
type ForwardTask struct {
	ID   string
	URLs []string
}

type NormalizeURL func(string) (canonical, kind string, ok bool)

const (
	ForwardMatchPR    = "pull_request"
	ForwardMatchIssue = "issue"
)

var githubMailMessageID = lazyre.New(`(?i)([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)/(pull|issues)/([1-9][0-9]*)(?:[/+@]|$)`)

// githubCanonicalRepoNum extracts "owner/repo#num" from a canonical GitHub PR/Issue URL.
func githubCanonicalRepoNum(canonical string) string {
	rest := strings.TrimPrefix(canonical, "https://github.com/")
	parts := strings.Split(rest, "/")
	if len(parts) != 4 {
		return ""
	}
	return parts[0] + "/" + parts[1] + "#" + parts[3]
}

// ForwardURLs deterministically extracts canonical GitHub PR and Issue URLs from an InboxItem's
// link, thread metadata, mail headers/Message-ID, and body/context without any LLM calls.
func ForwardURLs(it ForwardMessage, normalize NormalizeURL) (prs, issues, fallbackRepoNums []string) {
	seenPR := map[string]bool{}
	seenIssue := map[string]bool{}
	addURL := func(raw string) {
		canonical, kind, ok := normalize(raw)
		if !ok {
			return
		}
		switch kind {
		case ForwardMatchPR:
			if !seenPR[canonical] {
				seenPR[canonical] = true
				prs = append(prs, canonical)
			}
		case ForwardMatchIssue:
			if !seenIssue[canonical] {
				seenIssue[canonical] = true
				issues = append(issues, canonical)
			}
		}
	}
	for _, raw := range it.SourceURLs {
		addURL(raw)
	}
	if it.Mail != nil && it.Mail.MessageID != "" {
		if m := githubMailMessageID.FindStringSubmatch(it.Mail.MessageID); m != nil {
			addURL(fmt.Sprintf("https://github.com/%s/%s/%s", m[1], strings.ToLower(m[2]), m[3]))
		}
	}
	for _, text := range []string{it.Title, it.Preview, it.Body, it.Context} {
		for _, raw := range taskrefs.URLs(text) {
			addURL(raw)
		}
	}
	if repo, num, ok := strings.Cut(it.GitHubThread, "#"); ok {
		if n, err := strconv.ParseUint(num, 10, 64); err == nil && n > 0 {
			fallbackRepoNums = append(fallbackRepoNums, fmt.Sprintf("%s#%d", strings.ToLower(repo), n))
		}
	}
	return prs, issues, fallbackRepoNums
}

// inboxForwardTodoIndex holds canonical PR and Issue URL bindings for open task to-dos.
type inboxForwardTodoIndex struct {
	normalize      NormalizeURL
	prByURL        map[string][]string
	issueByURL     map[string][]string
	prByRepoNum    map[string][]string
	issueByRepoNum map[string][]string
}

func newInboxForwardTodoIndex(normalize NormalizeURL) *inboxForwardTodoIndex {
	return &inboxForwardTodoIndex{
		normalize:      normalize,
		prByURL:        map[string][]string{},
		issueByURL:     map[string][]string{},
		prByRepoNum:    map[string][]string{},
		issueByRepoNum: map[string][]string{},
	}
}

func (idx *inboxForwardTodoIndex) add(t ForwardTask) {
	addLink := func(raw string) {
		canonical, kind, ok := idx.normalize(raw)
		if !ok {
			return
		}
		repoNum := githubCanonicalRepoNum(canonical)
		if kind == ForwardMatchPR {
			if !slices.Contains(idx.prByURL[canonical], t.ID) {
				idx.prByURL[canonical] = append(idx.prByURL[canonical], t.ID)
			}
			if repoNum != "" && !slices.Contains(idx.prByRepoNum[repoNum], t.ID) {
				idx.prByRepoNum[repoNum] = append(idx.prByRepoNum[repoNum], t.ID)
			}
		} else if kind == ForwardMatchIssue {
			if !slices.Contains(idx.issueByURL[canonical], t.ID) {
				idx.issueByURL[canonical] = append(idx.issueByURL[canonical], t.ID)
			}
			if repoNum != "" && !slices.Contains(idx.issueByRepoNum[repoNum], t.ID) {
				idx.issueByRepoNum[repoNum] = append(idx.issueByRepoNum[repoNum], t.ID)
			}
		}
	}
	for _, raw := range t.URLs {
		addLink(raw)
	}
}

type todoForwardMatch struct {
	todoID       string
	canonicalURL string
	matchKind    string
}

// match finds the unique open to-do bound to one of the item's canonical GitHub PR/Issue URLs,
// preferring exact PR matches over Issue matches. Ambiguous matches (>1 open to-dos) return false.
func (idx *inboxForwardTodoIndex) match(it ForwardMessage) (todoForwardMatch, bool) {
	prs, issues, fallbackRepoNums := ForwardURLs(it, idx.normalize)
	if len(prs) == 0 && len(issues) == 0 && len(fallbackRepoNums) == 0 {
		return todoForwardMatch{}, false
	}

	// 1. Exact canonical PR URL match (highest precedence).
	if m, matched, ambiguous := idx.matchCandidates(prs, idx.prByURL, ForwardMatchPR); matched {
		return m, true
	} else if ambiguous {
		return todoForwardMatch{}, false
	}

	// 2. Exact canonical Issue URL match.
	if m, matched, ambiguous := idx.matchCandidates(issues, idx.issueByURL, ForwardMatchIssue); matched {
		return m, true
	} else if ambiguous {
		return todoForwardMatch{}, false
	}

	// 3. Fallback for GitHub shared numbering (e.g. notification URL uses /issues/N for PR #N, or thread owner/repo#N).
	// Still prefer PR bindings over Issue bindings, while preserving the event's exact canonical URL and kind when known.
	candidates := make([]repoNumCandidate, 0, len(prs)+len(issues)+len(fallbackRepoNums))
	seen := map[string]bool{}
	addCandidate := func(c repoNumCandidate) {
		if c.repoNum != "" && !seen[c.repoNum] {
			seen[c.repoNum] = true
			candidates = append(candidates, c)
		}
	}
	for _, u := range prs {
		addCandidate(repoNumCandidate{repoNum: githubCanonicalRepoNum(u), canonicalURL: u, matchKind: ForwardMatchPR})
	}
	for _, u := range issues {
		addCandidate(repoNumCandidate{repoNum: githubCanonicalRepoNum(u), canonicalURL: u, matchKind: ForwardMatchIssue})
	}
	for _, rn := range fallbackRepoNums {
		addCandidate(repoNumCandidate{repoNum: rn})
	}

	if m, matched, ambiguous := idx.matchRepoNumCandidates(candidates, idx.prByRepoNum, ForwardMatchPR); matched {
		return m, true
	} else if ambiguous {
		return todoForwardMatch{}, false
	}
	if m, matched, _ := idx.matchRepoNumCandidates(candidates, idx.issueByRepoNum, ForwardMatchIssue); matched {
		return m, true
	}
	return todoForwardMatch{}, false
}

type repoNumCandidate struct {
	repoNum      string
	canonicalURL string
	matchKind    string
}

func (idx *inboxForwardTodoIndex) matchCandidates(urls []string, table map[string][]string, kind string) (todoForwardMatch, bool, bool) {
	found := map[string]string{} // todoID -> first matched canonical URL
	for _, u := range urls {
		for _, id := range table[u] {
			if _, exists := found[id]; !exists {
				found[id] = u
			}
		}
	}
	if len(found) == 0 {
		return todoForwardMatch{}, false, false
	}
	if len(found) > 1 {
		return todoForwardMatch{}, false, true
	}
	for id, u := range found {
		return todoForwardMatch{todoID: id, canonicalURL: u, matchKind: kind}, true, false
	}
	return todoForwardMatch{}, false, false
}

func (idx *inboxForwardTodoIndex) matchRepoNumCandidates(candidates []repoNumCandidate, table map[string][]string, fallbackKind string) (todoForwardMatch, bool, bool) {
	found := map[string]todoForwardMatch{} // todoID -> first matched candidate
	seg := "issues"
	if fallbackKind == ForwardMatchPR {
		seg = "pull"
	}
	for _, c := range candidates {
		canonical, kind := c.canonicalURL, c.matchKind
		if canonical == "" {
			repo, num, ok := strings.Cut(c.repoNum, "#")
			if !ok || repo == "" {
				continue
			}
			n, err := strconv.ParseUint(num, 10, 64)
			if err != nil || n == 0 {
				continue
			}
			canonical = fmt.Sprintf("https://github.com/%s/%s/%d", repo, seg, n)
			kind = fallbackKind
		}
		for _, id := range table[c.repoNum] {
			if _, exists := found[id]; !exists {
				found[id] = todoForwardMatch{todoID: id, canonicalURL: canonical, matchKind: kind}
			}
		}
	}
	if len(found) == 0 {
		return todoForwardMatch{}, false, false
	}
	if len(found) > 1 {
		return todoForwardMatch{}, false, true
	}
	for _, m := range found {
		return m, true, false
	}
	return todoForwardMatch{}, false, false
}

// isSelfAuthoredInboxItem returns true when the Inbox item was authored by the owner themselves or by Persona.
func isSelfAuthoredInboxItem(it ForwardMessage, owner string, ownEmails []string) bool {
	if it.SelfAuthored {
		return true
	}
	for _, tag := range it.Tags {
		if strings.EqualFold(strings.TrimSpace(tag.Key), "self") && strings.EqualFold(strings.TrimSpace(tag.Value), "true") {
			return true
		}
	}

	ownNames := map[string]bool{}
	ownEmailSet := map[string]bool{}
	addOwn := func(raw string) {
		norm := normalizeAuthorIdentity(raw)
		if norm == "" {
			return
		}
		if strings.Contains(norm, "@") {
			ownEmailSet[norm] = true
		} else {
			ownNames[norm] = true
		}
	}
	addOwn(owner)
	for _, em := range ownEmails {
		addOwn(em)
	}
	if it.Mail != nil && strings.Contains(it.AccountName, "@") {
		addOwn(it.AccountName)
	}
	if len(ownNames) == 0 && len(ownEmailSet) == 0 {
		return false
	}

	matchesOwn := func(raw string) bool {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return false
		}
		if addr, err := mail.ParseAddress(raw); err == nil {
			if em := normalizeAuthorIdentity(addr.Address); em != "" && ownEmailSet[em] {
				return true
			}
			if name := normalizeAuthorIdentity(addr.Name); name != "" && ownNames[name] {
				return true
			}
		}
		norm := normalizeAuthorIdentity(raw)
		if norm == "" {
			return false
		}
		if strings.Contains(norm, "@") {
			return ownEmailSet[norm]
		}
		return ownNames[norm]
	}

	if matchesOwn(it.Sender) {
		return true
	}
	if it.Mail != nil {
		if matchesOwn(it.Mail.AuthorEmail) || matchesOwn(it.Mail.AuthorName) {
			return true
		}
	}
	for _, tag := range it.Tags {
		k := strings.ToLower(strings.TrimSpace(tag.Key))
		if (k == "sender" || k == "author") && matchesOwn(tag.Value) {
			return true
		}
	}
	return false
}

func normalizeAuthorIdentity(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "@")
	s = strings.Trim(s, `"'<>`)
	return strings.ToLower(strings.TrimSpace(s))
}
