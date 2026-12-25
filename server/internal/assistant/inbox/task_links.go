package inbox

import (
	"context"
	"strconv"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/taskrefs"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

// inboxItemNumber is the number of a GitHub item's own issue or pull request (its thread owner/repo#N); 0 for none.
func inboxItemNumber(it *InboxItem) uint64 {
	if it.Source != "github" || it.Connector == nil {
		return 0
	}
	m := inboxRepoThread.FindStringSubmatch(strings.TrimSpace(it.Connector.Thread))
	if m == nil {
		return 0
	}
	_, num, _ := strings.Cut(strings.TrimSpace(it.Connector.Thread), "#")
	n, _ := strconv.ParseUint(num, 10, 64)
	return n
}

func inboxIssueReference(it *InboxItem) taskrefs.IssueReference {
	ref := taskrefs.IssueReference{Title: it.Title, Preview: it.Preview, Context: it.Context}
	if it.Connector != nil {
		ref.Address = it.Connector.URL
	}
	if ref.Number = inboxItemNumber(it); ref.Number != 0 {
		ref.Repository = Repository(it)
	}
	return ref
}

func inboxClosesIndex(items map[string]*InboxItem) taskrefs.Closures {
	out := taskrefs.Closures{}
	for _, it := range items {
		out.Note(inboxIssueReference(it))
	}
	return out
}

// TaskLinkPass retains the row identities and newly linked items for one routing pass.
type TaskLinkPass struct {
	open, done []*InboxItem
	linked     map[*InboxItem]bool
}

func (d *Domain) LinkTaskURLs(ctx context.Context, idx taskrefs.ReferenceIndex) TaskLinkPass {
	b := &d.inboxBook
	linked := map[*InboxItem]bool{}
	var writes []*inboxWrite
	var items []*InboxItem
	var unlinked []string
	var closes taskrefs.Closures
	var done []*InboxItem
	b.mu.Lock()
	for _, it := range b.items {
		if !TaskLinkEligible(it) {
			continue
		}
		if !it.open() {
			if it.TodoID != "" {
				done = append(done, it) // its detail still names a task: the one doing the work now (#6546)
			}
			continue
		}
		if it.TodoID != "" {
			if repo := Repository(it); repo != "" {
				if t, ok := idx.Task(it.TodoID); ok && t.InboxItem != it.ID && (it.TodoForward == nil || it.TodoForward.TodoID != it.TodoID) && !t.NamesRepository(repo) {
					w := beginWrite(it)
					unlinked = append(unlinked, it.ID+" from "+it.TodoID)
					it.TodoID = ""
					b.settle(w)
					writes = append(writes, w)
					continue // one write per item a pass: a URL of it can link it on the next one
				}
			}
		}
		if it.TodoID == "" {
			if closes == nil {
				closes = inboxClosesIndex(b.items)
			}
			id := idx.Match(inboxIssueReference(it), closes)
			if id != "" {
				w := beginWrite(it)
				it.TodoID = id
				b.settle(w)
				writes = append(writes, w)
				linked[it] = true
			}
		}
		if it.TodoID != "" {
			items = append(items, it)
		}
	}
	b.mu.Unlock()
	for _, u := range unlinked {
		d.deps.Logf("inbox: unlinked %s: the task does not name the item's repository", u)
	}
	failed := d.saveWrites(ctx, writes, "its task URL link")
	kept := items[:0]
	for _, it := range items {
		if !failed[it.ID] {
			kept = append(kept, it)
		}
	}
	return TaskLinkPass{open: kept, done: done, linked: linked}
}

func (d *Domain) FollowOpenTasks(ctx context.Context, pass TaskLinkPass, current func(string) (string, bool)) {
	d.followContinuations(ctx, pass.open, current)
}

func (d *Domain) FollowFiledTasks(ctx context.Context, pass TaskLinkPass, current func(string) (string, bool)) {
	d.followContinuations(ctx, pass.done, current)
}

// followContinuations moves items linked to a closed task to the one open task that carries it on
// (currentTaskOf), and saves them: open items from deliverTaskInbox, handled ones from linkInboxTaskURLs (#6546). The
// move does not count as a new message.
func (d *Domain) followContinuations(ctx context.Context, items []*InboxItem, current func(string) (string, bool)) {
	b := &d.inboxBook
	b.mu.Lock()
	linkedTo := map[*InboxItem]string{}
	for _, it := range items {
		if it.TodoID != "" && TaskLinkEligible(it) {
			linkedTo[it] = it.TodoID
		}
	}
	b.mu.Unlock()
	moves := map[*InboxItem]string{}
	now := map[string]string{}
	for it, id := range linkedTo {
		cur, seen := now[id]
		if !seen {
			cur, _ = current(id)
			now[id] = cur
		}
		if cur != "" && cur != id {
			moves[it] = cur
		}
	}
	if len(moves) == 0 {
		return
	}
	var writes []*inboxWrite
	b.mu.Lock()
	for it, to := range moves {
		if b.items[it.ID] != it || it.TodoID != linkedTo[it] || !TaskLinkEligible(it) {
			continue // moved or relinked meanwhile
		}
		w := beginWrite(it)
		it.TodoID = to
		b.settle(w)
		writes = append(writes, w)
		d.deps.Logf("inbox: %s: its task %s was closed and %s carries it on: linked there", it.ID, linkedTo[it], to)
	}
	b.mu.Unlock()
	d.saveWrites(ctx, writes, "its link to the task that carries on its closed one")
}

func (d *Domain) FileFinishedTasks(ctx context.Context, pass TaskLinkPass, pending map[string]bool, finished func(string) (string, bool)) {
	b := &d.inboxBook
	var writes []*inboxWrite
	for _, it := range pass.open {
		b.mu.Lock()
		var id string
		if taskDoneFileable(it) {
			id = it.TodoID
		}
		b.mu.Unlock()
		if id == "" {
			continue
		}
		title, done := finished(id)
		if !done || pending[it.ID] {
			continue
		}
		b.mu.Lock()
		if b.items[it.ID] == it && taskDoneFileable(it) && it.TodoID == id {
			now := d.deps.Clock.Now()
			w := beginWrite(it)
			it.done(now, doneByManager)
			b.chainAdd(it, InboxChainEntry{Kind: ChainDone, At: now.UTC(), By: doneByManager, Text: i18n.T(b.userLang(), "assistant-inbox_chain.done_task"),
				Detail: textfmt.Cut(title, 60), Link: &InboxChainLink{Type: LinkTodo, ID: id}})
			it.SettledOf = taskDoneEvidence(id)
			b.settle(w)
			writes = append(writes, w)
		}
		b.mu.Unlock()
	}
	d.saveWrites(ctx, writes, "its filing for a finished task")
}

// taskDoneFileable reports whether finishing the linked task can file the item. A reopened item
// keeps its state when the same task completion was already recorded. Under b.mu.
func taskDoneFileable(it *InboxItem) bool {
	return it.open() && it.TodoID != "" && it.SettledOf != taskDoneEvidence(it.TodoID)
}

// taskDoneEvidence is SettledOf for an item filed because its to-do finished.
func taskDoneEvidence(todoID string) string { return "todo:" + todoID }
