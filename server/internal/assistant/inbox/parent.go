package inbox

import (
	"strings"
	"unicode"

	"github.com/shannon0321/jarvis/server/internal/connector"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

// The kinds of parent.
const (
	ParentInbox   = "inbox"
	ParentTodo    = "todo"
	ParentSession = "session" // id "<machine>/<session>"
)

// Who set a parent: a user's is never replaced by one that comes on its own; a connector's replaces continues.
const (
	ParentByContinues = "continues"
	ParentByConnector = "connector"
	ParentByUser      = "user"
)

// maxParentDepth is how many parents up an item may sit (its parent's parent… counted); maxParentID bounds an id.
const (
	maxParentDepth = 8
	maxParentID    = 256
)

type InboxParent struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
	By   string `json:"by,omitempty"`
}

var (
	errParentKind  = i18n.ErrEnglish("inbox-errors.parent_kind")
	errParentID    = i18n.ErrEnglish("inbox-errors.parent_id")
	errParentCycle = i18n.ErrEnglish("inbox-errors.parent_cycle")
	errParentDeep  = i18n.ErrEnglish("inbox-errors.parent_deep")
)

func knownParentKind(k string) bool {
	return k == ParentInbox || k == ParentTodo || k == ParentSession
}

func checkParentRef(kind, id string) error {
	if !knownParentKind(kind) {
		return errParentKind
	}
	if id == "" || len(id) > maxParentID || strings.TrimSpace(id) != id || strings.IndexFunc(id, unicode.IsControl) >= 0 {
		return errParentID
	}
	return nil
}

// thingParent is the parent a connector gave a thing, nil when it gave none or one that does not hold up.
func thingParent(t connector.InboxThing) *InboxParent {
	if t.Parent == nil || checkParentRef(t.Parent.Kind, t.Parent.ID) != nil {
		return nil
	}
	return &InboxParent{Kind: t.Parent.Kind, ID: t.Parent.ID, By: ParentByConnector}
}

// offerParent gives it p unless what it has outranks p (the user's beats a connector's beats continues). An inbox
// parent that would make a cycle or sit it too deep is dropped. Under b.mu.
func (b *inboxBook) offerParent(it *InboxItem, p *InboxParent) {
	if p == nil {
		return
	}
	if cur := it.Parent; cur != nil && (cur.By == ParentByUser || (cur.By == ParentByConnector && p.By == ParentByContinues)) {
		return
	}
	if p.Kind == ParentInbox && b.parentFits(it.ID, p.ID) != nil {
		return
	}
	it.Parent = p
	if p.Kind == ParentInbox { // grown out of another chat / source's item: related across atoms (events.go)
		relate(it, b.items[p.ID])
	}
}

// parentFits says whether item id may hang under the item parent: not itself or one of its own descendants, and
// with its ancestors within maxParentDepth. Under b.mu.
func (b *inboxBook) parentFits(id, parent string) error {
	depth := 1
	for cur, seen := parent, map[string]bool{}; ; depth++ {
		if cur == id || seen[cur] {
			return errParentCycle
		}
		seen[cur] = true
		if depth > maxParentDepth {
			return errParentDeep
		}
		up := b.items[cur]
		if up == nil || up.Parent == nil {
			break
		}
		if up.Parent.Kind != ParentInbox {
			depth++ // the todo or session on top is a level too
			break
		}
		cur = up.Parent.ID
	}
	if depth > maxParentDepth {
		return errParentDeep
	}
	return nil
}
