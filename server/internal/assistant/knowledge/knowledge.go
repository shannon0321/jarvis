package knowledge

import (
	"errors"
	"path/filepath"

	"github.com/shannon0321/jarvis/server/internal/identity"
	engine "github.com/shannon0321/jarvis/server/internal/knowledge"
	"github.com/shannon0321/jarvis/server/internal/knowledgemcp"
)

var errUnavailable = errors.New("engineering knowledge is unavailable")

// Dependencies of the knowledge store's settings; Store is injected by tests.
type Dependencies struct {
	Store *engine.Engine
	HTTP  bool
}

// Domain is the manager's knowledge store: its status and its owner-only configuration (settings.go).
type Domain struct {
	store       *engine.Engine
	httpEnabled bool
}

func New(d Dependencies) *Domain {
	if d.Store == nil {
		d.Store = engine.New(engine.Options{StateDir: filepath.Join(identity.HomeDir(), "knowledge")})
	}
	return &Domain{store: d.Store, httpEnabled: d.HTTP}
}

func (d *Domain) HTTPEnabled() bool { return d != nil && d.httpEnabled }

func (d *Domain) Mounted() bool { return d != nil && d.store.Mounted() }

func (d *Domain) Session(identity string) *knowledgemcp.Server {
	return knowledgemcp.New(d.store, "session", identity)
}
