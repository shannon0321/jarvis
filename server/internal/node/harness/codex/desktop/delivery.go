package desktop

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/nodeclient"
	"github.com/shannon0321/jarvis/server/internal/sqlitecli"
)

const startGrace = 20 * time.Second

type turnStart struct {
	at   time.Time
	mark string
}

// StartPending covers the gap between a native start receipt and its turn record.
func (d *Catalog) StartPending(home, thread, mark string) bool {
	raw, ok := d.starts.Load(home + "\x00" + thread)
	if !ok {
		return false
	}
	start := raw.(turnStart)
	return d.now().Sub(start.at) < startGrace && start.mark == mark
}

func (d *Catalog) RecordStart(home, thread, mark string) {
	d.starts.Store(home+"\x00"+thread, turnStart{at: d.now(), mark: mark})
}

func TurnInput(text string, paths []string) []map[string]any {
	input := []map[string]any{}
	if text != "" {
		input = append(input, map[string]any{"type": "text", "text": text, "text_elements": []any{}})
	}
	for _, path := range paths {
		input = append(input, map[string]any{"type": "localImage", "path": path})
	}
	return input
}

// HistoryLastTurn reads the last turn of src's thread in the App's history database (chats whose rollout the App
// deleted, codex_apphistory.go): its id and status ("inProgress" while it runs).
func HistoryLastTurn(db, thread string) (id, status string, ok bool) {
	sqlite, err := exec.LookPath("sqlite3")
	if db == "" || err != nil || !nodeclient.ValidSessionID(thread) {
		return "", "", false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	q := fmt.Sprintf("SELECT turn_id, status FROM thread_turns WHERE thread_id = '%s' ORDER BY rollout_ordinal DESC LIMIT 1", thread)
	out, err := exec.CommandContext(ctx, sqlite, "-readonly", "-bail", "-noheader", "-list", "-separator", "\x1f", "-cmd", ".timeout 2000", sqlitecli.Target(db), q).Output()
	if err != nil {
		return "", "", false
	}
	parts := strings.SplitN(strings.TrimSpace(string(out)), "\x1f", 2)
	if len(parts) != 2 {
		return "", "", false
	}
	return parts[0], parts[1], true
}
