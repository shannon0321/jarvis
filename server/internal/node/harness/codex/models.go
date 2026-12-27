package codex

import (
	"path/filepath"
	"slices"

	"github.com/shannon0321/jarvis/server/internal/modelcatalog"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type codexCachedModel = modelcatalog.CodexCachedModel

func ReadHomeModelWindows(home string) map[string]int { return modelcatalog.ReadHomeModelWindows(home) }

func ReadHomeModelEfforts(home string) (map[string]ModelEfforts, bool) {
	return modelcatalog.ReadHomeModelEfforts(home)
}

func ReadHomeModels(home string) []proto.AgentModel {
	if home == "" {
		return []proto.AgentModel{}
	}
	return modelcatalog.Builtin("codex").Catalog.Normalize(modelcatalog.CodexCacheModels(
		filepath.Join(home, "models_cache.json"), filepath.Join(home, "config.toml")))
}

// reconcileCodexEffort picks a valid effort on meta when a model switch leaves the previous effort incompatible.
func ReconcileEffort(meta ModelEfforts) string {
	if len(meta.Levels) == 0 {
		return ""
	}
	if meta.Default != "" && slices.Contains(meta.Levels, meta.Default) {
		return meta.Default
	}
	if slices.Contains(meta.Levels, "medium") {
		return "medium"
	}
	return meta.Levels[0]
}
