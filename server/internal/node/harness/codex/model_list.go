package codex

import (
	"context"

	"github.com/shannon0321/jarvis/server/internal/modelcatalog"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Thinking effort of a Codex thread Persona drives through its app-server: a session listed
// from an app-server (source_kind codex_app_server) or a herdr pane joined on one (codex_daemon.go). The phone's
// messages are turn/start / turn/steer there, so the effort is the thread's own setting, not keys typed into a TUI:
//
//   - Shown: what the app-server says the thread is configured with (thread/read's reasoningEffort, every refresh, and
//     thread/settings/updated), else what its rollout last ran with, then its model's default from model/list; the
//     choices are what the thread's model takes (model/list's supportedReasoningEfforts), Codex's whole list when the
//     model is not listed.
//   - Set: thread/settings/update, which applies from the next turn whoever starts it (the TUI's too). Only an
//     app-server that answers it with -32601 (method not found: it is experimental in 0.163) gets the choice kept for
//     later (codexPending): it goes with the phone's next turn/start (turn/steer takes none) and stays shown as the
//     session's effort until then. Any other failure (the connection gone, no answer in time, Codex refusing it) is
//     the phone's error, and nothing is kept for a later turn to carry.
//
// Permission modes stay Claude's: a Codex thread's approvals and sandbox are not changed from the phone. Panes on the
// terminal route, subagents, the Codex App's own chats and a compatible CLI keep refusing both (modes.go).

// codexModelEfforts is what model/list says about a model's efforts.
type ModelEfforts struct {
	Levels  []string            // weakest first; empty: it takes none
	Default string              // what it runs with when the thread sets none
	Tiers   []proto.ServiceTier // native model/list speed choices
}

// listModels is what an App-Server answers model/list with, at most pages of it. Its rows are written like the ones the
// CLI keeps in models_cache.json.
func listModels(ctx context.Context, call func(context.Context, string, any, any) error, hidden bool, pages int) (rows []codexCachedModel, err error) {
	params := map[string]any{}
	if hidden {
		params["includeHidden"] = true
	}
	for cursor := ""; pages > 0; pages-- {
		var page struct {
			Data []codexCachedModel `json:"data"`
			Next string             `json:"nextCursor"`
		}
		if err := call(ctx, "model/list", params, &page); err != nil {
			return nil, err
		}
		rows = append(rows, page.Data...)
		if page.Next == "" || page.Next == cursor {
			break
		}
		cursor = page.Next
		params["cursor"] = cursor
	}
	return rows, nil
}

// Both external and Persona-owned app-servers advertise the same model metadata.
func ReadModels(ctx context.Context, call func(context.Context, string, any, any) error) (map[string]ModelEfforts, error) {
	rows, err := listModels(ctx, call, true, 20)
	if err != nil {
		return nil, err
	}
	models := make(map[string]ModelEfforts, len(rows))
	for _, m := range rows {
		levels, def, tiers := m.efforts()
		for _, k := range []string{m.Model, m.ID} {
			if k != "" {
				models[k] = ModelEfforts{Levels: modelcatalog.Efforts(levels), Default: def, Tiers: tiers}
			}
		}
	}
	return models, nil
}
