package codex

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

// NewestStateDB chooses the highest numbered Codex state database in paths.
func NewestStateDB(paths []string) string {
	return newestDatabase(paths, "state_")
}

// NewestHistoryDB chooses the highest numbered native history database in paths.
func NewestHistoryDB(paths []string) string {
	return newestDatabase(paths, "thread_history_")
}

func newestDatabase(paths []string, prefix string) string {
	best, bestN := "", -1
	for _, p := range paths {
		n, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(filepath.Base(p), prefix), ".sqlite"))
		if err == nil && n > bestN {
			best, bestN = p, n
		}
	}
	return best
}

// DecodeThreads projects the SQLite rows, deriving a title from the opening when a native name holds context.
func DecodeThreads(out []byte) (map[string]AppThread, error) {
	byID := map[string]AppThread{}
	if len(bytes.TrimSpace(out)) == 0 { // no row: none of the sidebar's chats is in the database
		return byID, nil
	}
	var rows []struct {
		AppThread
		Name          string `json:"name"`
		QuotedOpening string `json:"quotedOpening"`
		ContextPrompt string `json:"contextPrompt"`
	}
	if err := json.Unmarshal(out, &rows); err != nil {
		return nil, err
	}
	for _, r := range rows {
		if _, _, quoted := transcript.QuotedReferencePrompt(r.QuotedOpening); quoted {
			r.OpeningPrompt = transcript.BoundOpeningPrompt(r.QuotedOpening)
			title, derived := (ThreadTitle{Name: r.Name}).Resolve(r.QuotedOpening)
			r.Title = title
			if derived {
				r.TitleSource = proto.TitleSourcePrompt
			}
		} else if r.ContextPrompt != "" {
			if caption := harness.PromptTitle(r.ContextPrompt); caption != "" {
				r.Title = caption
			}
		} else if r.Name == "" && isClippedReferencePreview(r.Title) {
			r.Title, r.TitleSource = "", proto.TitleSourcePrompt
		}
		byID[r.ID] = r.AppThread
	}
	return byID, nil
}
