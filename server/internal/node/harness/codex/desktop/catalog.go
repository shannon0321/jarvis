package desktop

import (
	"context"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/harness/codex"
	"github.com/shannon0321/jarvis/server/internal/stampcache"
)

const projectRefresh = codex.NativeDBRefresh

// Catalog caches one complete project snapshot and sidebar per desktop home.
type Catalog struct {
	modelsMu     sync.Mutex
	models       map[string]modelEntry
	rolloutTurns sync.Map
	starts       sync.Map
	threads      *stampcache.Cache[map[string]codex.AppThread]
	mu           sync.Mutex
	projects     map[string]*projectCache
	states       sync.Map // home to stateCache
	now          func() time.Time
	database     func(home string) string
	query        func(ctx context.Context, db, query string) ([]byte, error)
}

func NewCatalog(now func() time.Time, database func(string) string, query func(context.Context, string, string) ([]byte, error), threads *stampcache.Cache[map[string]codex.AppThread]) *Catalog {
	return &Catalog{models: make(map[string]modelEntry), threads: threads, now: now, database: database, query: query, projects: make(map[string]*projectCache)}
}
