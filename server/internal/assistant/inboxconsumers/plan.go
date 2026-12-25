package inboxconsumers

import (
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db"
)

// Received plans what handles a new item version. It runs on the ingest paths, at times under the Inbox's lock: no
// I/O, no locks. No rule is loaded yet, so it files nothing and owes nothing.
func (d *Domain) Received(assistantwire.InboxEvent) db.InboxPlan { return db.InboxPlan{} }
