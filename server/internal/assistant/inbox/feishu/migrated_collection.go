package feishu

import (
	"cmp"
	"crypto/sha1"
	"encoding/hex"
	"strconv"
	"time"

	"github.com/shannon0321/jarvis/server/internal/connector"
)

func AppendChatThread(b []byte, feed string, account int) []byte {
	b = append(b, "chat:"...)
	if account > 1 {
		b = append(strconv.AppendInt(b, int64(account), 10), ':')
	}
	return append(b, feed...)
}

func AppendDocThread(b []byte, notice string) []byte {
	return append(append(b, "doc:"...), notice...)
}

func AppendMomentThread(b []byte, post string) []byte {
	return append(append(b, "moment:"...), post...)
}

// MigrationBook binds a collection to the Inbox book's thread index and write round.
type MigrationBook interface {
	Thread(key string) (MigratedItem, *FinishedThread)
	HasItem(id string) bool
	AddItem(connectorID, source, id string, item connector.InboxThing, started time.Time)
}

type MigratedItem interface {
	Current() MigratedVersion
	Settle(thing connector.InboxThing, now time.Time)
	Update(thing connector.InboxThing, changes MigratedChanges, now time.Time)
}

type MigratedVersion struct {
	Last, Tier, Reason string
	Read               bool
}

type MigratedChanges struct {
	NewMove, Retier, Read, FileRead bool
}

type FinishedThread struct {
	Last      string
	UpdatedAt time.Time
}

// ApplyMigrated reconciles one batch against legacy thread identities. The
// book applies each transition in the same locked collection round.
func ApplyMigrated(book MigrationBook, connectorID string, things []connector.InboxThing, now time.Time, window time.Duration) {
	for _, t := range things {
		source := cmp.Or(t.Extra.Source, connectorID)
		open, done := book.Thread(source + "\x00" + t.Thread)
		switch {
		case t.Done != "":
			if open != nil {
				open.Settle(t, now)
			}
		case open != nil:
			open.Update(t, migrationChanges(open.Current(), t), now)
		case eligibleMigratedItem(t, done, now, window):
			itemID := t.Extra.LegacyID
			if itemID == "" || book.HasItem(itemID) {
				sum := sha1.Sum([]byte(t.Thread + "\n" + t.Last))
				itemID = connectorID + ":" + hex.EncodeToString(sum[:8])
			}
			started := t.Extra.StartedAt
			if started.IsZero() {
				started = t.At
			}
			book.AddItem(connectorID, source, itemID, t, started)
		}
	}
}

func eligibleMigratedItem(t connector.InboxThing, done *FinishedThread, now time.Time, window time.Duration) bool {
	return !t.Read && now.Sub(t.At) <= window && (done == nil || done.Last != t.Last && t.At.After(done.UpdatedAt))
}

func migrationChanges(previous MigratedVersion, t connector.InboxThing) MigratedChanges {
	move := previous.Last != t.Last
	tier := previous.Tier
	if t.Tier != "" {
		tier = string(t.Tier)
	}
	markRead := t.Read && (move || !previous.Read)
	return MigratedChanges{
		NewMove:  move,
		Retier:   !move && t.Tier != "" && (previous.Tier != tier || previous.Reason != t.Why),
		Read:     markRead,
		FileRead: markRead && tier != "" && tier != string(connector.TierAction),
	}
}
