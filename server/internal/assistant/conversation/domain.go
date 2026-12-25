package conversation

import (
	"context"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Catalog is the Manager's view of its assistant sessions and their conversation spaces.
type Catalog interface {
	AssistantRoute(context.Context) (machine, main string)
	ConversationSessions(ctx context.Context, machine string) ([]proto.Session, error)
	ListedConversation(machine, id string) (proto.Session, bool)
	ConversationSpace(proto.Session) string
	ConversationName(proto.Session, string) string
	ConversationLocation(context.Context) *time.Location
}

// ExtensionAccess applies the grants of the extension named in the request.
type ExtensionAccess interface {
	CanReadConversation(context.Context, proto.Session) bool
	CheckExtensionConversation(ctx context.Context, machine, id string) (stop bool, err error)
	ConversationOrigins() func(id string) string
	ConversationStarted(id string) time.Time
}

// Transcript reads lazy text and image references from one physical session.
type Transcript interface {
	ReadConversation(ctx context.Context, machine, id string, window ReadWindow) (Page, error)
}

type ReadWindow struct {
	AfterSeq *int
	Turns    int
}

type Page struct {
	Items     []proto.Item `json:"items"`
	MoreAfter bool         `json:"more_after"`
	Partial   bool         `json:"partial"`
}

type Dependencies struct {
	Catalog    Catalog
	Extension  ExtensionAccess
	Transcript Transcript
	Notices    RelayNotices
	NoDevice   error
	Now        func() time.Time
	Logf       func(string, ...any)
}

type Domain struct {
	catalog    Catalog
	extension  ExtensionAccess
	transcript Transcript
	notices    RelayNotices
	noDevice   error
	now        func() time.Time
	logf       func(string, ...any)
}

func New(deps Dependencies) *Domain {
	return &Domain{
		catalog: deps.Catalog, extension: deps.Extension, transcript: deps.Transcript,
		notices: deps.Notices, noDevice: deps.NoDevice, now: deps.Now, logf: deps.Logf,
	}
}
