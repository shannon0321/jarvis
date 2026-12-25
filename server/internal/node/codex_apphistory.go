package node

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/shannon0321/jarvis/server/internal/filemeta"
	"github.com/shannon0321/jarvis/server/internal/sqlitecli"

	"github.com/shannon0321/jarvis/server/internal/node/harness/codex"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

// codexAppHistoryWait bounds one read of the native SQLite history.
const codexAppHistoryWait = 30 * time.Second

// codexHistoryDBPath is the newest history database in home (thread_history_1.sqlite in 2026-11).
func codexHistoryDBPath(home string) string {
	paths, _ := codexAppDBGlob(filepath.Join(home, "thread_history_*.sqlite"))
	return codex.NewestHistoryDB(paths)
}

// codexAppHistoryDir identifies the retired disk projection directory for export checks.
func (n *Node) codexAppHistoryDir() string {
	if n.dir == "" || n.sessionScope != nil {
		return ""
	}
	return filepath.Join(n.dir, "codex-app-history")
}

// withoutGoneRollout clears a source's rollout when the file is gone: the registry keeps a path once known (the App
// deletes a rollout after moving its history into the database), as listedCodexSource does for the list.
func withoutGoneRollout(src codexSource, pass *listPass) codexSource {
	if src.path != "" {
		if _, err := pass.stat(src.path); err != nil && errors.Is(err, os.ErrNotExist) {
			src.path = ""
		}
	}
	return src
}

// codexAppHistoryChat: session id is an App chat with no rollout, whose transcript comes from the App's database.
func (n *Node) codexAppHistoryChat(id string) (codexSource, codex.AppThread, bool) {
	if n.sessionScope != nil {
		// Scoped nodes discover and validate the CWD of their own file-backed sessions.
		return codexSource{}, codex.AppThread{}, false
	}
	src, ok := n.codexSource(id)
	if !ok || n.codexBlocked(id) || n.ownedAssistantSource(id) { // as findTranscriptPath: no transcript of these here
		return codexSource{}, codex.AppThread{}, false
	}
	if t, paginated := codexPaginatedThreadOf(src); paginated {
		if _, thread, err := n.codexOwner(id); err == nil && thread.path != "" {
			t.RolloutPath = thread.path
		}
		if codex.IsContinuation(t.RolloutPath) {
			return src, t, true
		}
	}
	src = withoutGoneRollout(src, nil)
	if src.path != "" || rolloutPath(src.home, src.thread) != "" {
		return codexSource{}, codex.AppThread{}, false // a rollout is there: it is the transcript
	}
	t, ok := codexAppThreadOf(src)
	return src, t, ok
}

// indexedCodexFile keeps an in-memory paging cursor over a CLI's native SQLite history.
func (n *Node) indexedCodexFile(id string) (*transcript.File, error) {
	src, thread, ok := n.codexAppHistoryChat(id)
	if !ok {
		return nil, nil
	}
	db := codexHistoryDBPath(src.home)
	if db == "" {
		return nil, nil
	}
	source := transcript.IndexedSource{
		Revision: func() string {
			stamp := filemeta.Stamp(db) + filemeta.Stamp(db+"-wal")
			return thread.RolloutPath + ":" + strconv.FormatInt(thread.UpdatedAtMs, 10) + ":" + stamp
		},
		Update: func(checkpoint any) (transcript.IndexedUpdate, error) {
			ctx, cancel := context.WithTimeout(context.Background(), codexAppHistoryWait)
			defer cancel()
			return codex.ReadHistoryUpdate(ctx, db, thread, checkpoint, sqlitecli.QueryUntil)
		},
	}
	identity := "history:" + codex.PathTag(db) + ":" + thread.ID
	n.mu.Lock()
	file := n.files[id]
	n.mu.Unlock()
	if file == nil {
		candidate := transcript.NewIndexedFile(identity, source, transcript.Sources{WindowBytes: transcriptLimits.Window, Agent: "codex"})
		if err := candidate.PrefetchIndexed(); err != nil {
			return nil, err
		}
		n.mu.Lock()
		file = n.files[id]
		if file == nil {
			n.files[id] = candidate
			n.used(id)
			n.evictFiles()
			n.mu.Unlock()
			return candidate, nil
		}
		n.mu.Unlock()
	}
	if err := file.BindIndexed(identity, source); err != nil {
		return nil, err
	}
	n.mu.Lock()
	n.used(id)
	n.mu.Unlock()
	return file, nil
}

func (n *Node) refreshCodexAppHistory(id string) error {
	_, err := n.indexedCodexFile(id)
	return err
}

func (n *Node) indexedHistoryMeta(id string) (quickMeta, int64, bool) {
	n.mu.Lock()
	history := n.files[id]
	n.mu.Unlock()
	if history == nil || !history.Indexed() || history.LastSeq() == 0 {
		return quickMeta{}, 0, false
	}
	tm := history.Meta()
	m := quickMeta{codex: tm.Codex, first: tm.FirstUser, outputTokens: tm.OutputTokens,
		lastText: tm.LastText, model: tm.Model, effort: tm.Effort,
		contextTokens: tm.ContextTokens, contextWindow: tm.ContextWindow,
		autoCompactThreshold: tm.AutoCompactThreshold, latestContextRequest: tm.LatestContextRequest, plan: tm.Plan}
	return m, int64(history.LastSeq()), true
}
