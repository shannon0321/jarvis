package inbox

import (
	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

// githubThreadURL: a pull request's or an issue's page on github.com (a comment's anchor allowed), the discussions
// whose new comments and reviews go to the task's agent; not a CI run (/actions…) or any other page.
var githubThreadURL = lazyre.New(`^https://github\.com/[\w.-]+/[\w.-]+/(?:pull|issues)/[1-9][0-9]*(?:[/#?].*)?$`)

// inboxThreadURL is the web address of a GitHub connector item's PR or issue discussion, the only kind whose new
// messages go to the task's agent as well (#7346); "" for any other item, a GitHub CI item included.
func inboxThreadURL(it *InboxItem) string {
	if it.Source != "github" || it.Connector == nil || !githubThreadURL.MatchString(it.Connector.URL) {
		return ""
	}
	return it.Connector.URL
}

type inboxTaskSignal struct {
	last  string
	count int
}

// inboxDeliveryOf reserves only GitHub thread messages for direct worker delivery. Under b.mu.
func inboxDeliveryOf(it *InboxItem, linked bool) (WorkerMessage, bool) {
	url := inboxThreadURL(it)
	if url == "" || it.TodoID == "" || !it.open() || it.Kind == KindBot || !TaskLinkEligible(it) ||
		ownSend(it, it.Last) || it.taskSignal.last != "" && it.taskSignal.last == it.Last {
		return WorkerMessage{}, false
	}
	n, seq := receivedSince(it, it.taskSignal.count, linked)
	it.taskSignal = inboxTaskSignal{last: it.Last, count: seq}
	return WorkerMessage{Todo: it.TodoID, Key: it.ID + "@" + it.Last,
		Item: it.ID, Sender: textfmt.Clip(textfmt.OneLine(it.Sender), 40), Preview: textfmt.Clip(textfmt.OneLine(it.Preview), 140), Count: n, URL: url,
	}, true
}

// receivedSince counts the messages received since the item's count was last reserved, and returns the current count
// as the next watermark. since 0 (nothing counted yet in this run of the manager): an item linked just now counts every
// message its item count holds, any other only the newest received entry, the one surely new. A mail item's count is
// its unread count, which can fall below the watermark when mail is read elsewhere; its next batch then counts as one
// and still signals.
func receivedSince(it *InboxItem, since int, linked bool) (n, seq int) {
	seq = it.Count
	if since > 0 {
		return max(it.Count-since, 1), seq
	}
	if linked {
		return max(it.Count, 1), seq
	}
	for i := len(it.Chain) - 1; i >= 0; i-- {
		if it.Chain[i].Kind == ChainReceived {
			return max(it.Chain[i].Count, 1), seq
		}
	}
	return 1, seq
}

type WorkerMessage struct {
	Todo, Key, Item, Sender, Preview, URL string
	Count                                 int
}

// ReserveWorkerMessages reads task eligibility outside the Book lock, then
// reserves each still-current delivery under the same lock as its watermark.
func (d *Domain) ReserveWorkerMessages(pass TaskLinkPass, eligible func(string) bool) []WorkerMessage {
	d.mu.Lock()
	ids := make([]string, len(pass.open))
	for i, it := range pass.open {
		ids[i] = it.TodoID
	}
	d.mu.Unlock()

	canDeliver := make(map[string]bool)
	for _, id := range ids {
		if _, seen := canDeliver[id]; !seen && id != "" {
			canDeliver[id] = eligible(id)
		}
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	var events []WorkerMessage
	for i, it := range pass.open {
		if it.TodoID != ids[i] || !canDeliver[it.TodoID] {
			continue
		}
		if event, ok := inboxDeliveryOf(it, pass.linked[it]); ok {
			events = append(events, event)
		}
	}
	return events
}
