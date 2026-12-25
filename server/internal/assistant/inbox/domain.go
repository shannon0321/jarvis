package inbox

import (
	"context"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/inbox/feishu"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/connector"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

type GroupSource interface {
	Fallback(context.Context, string, connector.GroupFallback) (connector.GroupFallbackResult, error)
	Append(context.Context, string, connector.GroupAppend) (connector.InboxThing, error)
}

type DraftSource interface {
	DraftProfile(context.Context) (owner, language string)
	DraftNotes(context.Context) string
	DraftContext(context.Context) (assistantwire.ExtensionContextResult, error)
}

type DraftModel interface {
	CompleteDraft(context.Context, string, string, int) (string, error)
}

type Clock interface {
	Now() time.Time
	After(time.Duration) <-chan time.Time
}

type Sources interface {
	Config(context.Context) (assistantwire.InboxConfig, error)
	SettledThreads(context.Context, string, []string) (map[string]string, error)
	ReplyToSource(context.Context, string, connector.InboxReply, string) error
	GroupHistory(context.Context, string, connector.GroupToolCall) (string, error)
}

type Publisher interface {
	InboxChanged(context.Context, assistantwire.InboxChanged)
	InboxNeedsYou(int)
}

type Dependencies struct {
	Store         func() Store
	Settings      func() RuleSettings
	Sources       Sources
	Publisher     Publisher
	Language      func() i18n.Lang
	ObserveSource func(context.Context, assistantwire.InboxSource)

	Forwarding   Forwarding
	TaskLinks    TaskLinks
	ForwardStore ForwardStore
	GroupSource  GroupSource
	Drafts       DraftSource
	Model        DraftModel
	Clock        Clock
	Logf         func(string, ...any)
}

type Domain struct {
	inboxBook
	collectionMu sync.Mutex
	epoch        string
	seq          uint64
	deps         Dependencies
	groups       grouping
	draftContext draftContext
	forward      forwardLedger
	routing      taskPass
	earlyForward taskPass
}

func New(deps Dependencies) *Domain {
	if deps.Store == nil {
		deps.Store = func() Store { return nil }
	}
	if deps.Settings == nil {
		deps.Settings = func() RuleSettings { return nil }
	}
	d := &Domain{deps: deps}
	d.lang = deps.Language
	if deps.Sources != nil {
		d.feishu = feishu.New(settlementBook{d}, deps.Clock.Now, deps.Logf)
	}
	return d
}

type grouping struct {
	mu              sync.Mutex
	running         map[[2]string]struct{}
	undeclared      map[string]bool
	missingFallback map[string]bool
	wg              sync.WaitGroup
}
