package launchpolicy

import (
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// BindMessages pins the per-process model, limits and profile before Claude
// reads any settings. Unlisted IDs cannot reach the gateway's default route.
func BindMessages(root, name, id string, catalog []proto.ProviderModel, env *[]string) error {
	dir, err := ClaudeDirectory(root, name)
	if err != nil {
		return err
	}
	if dir == "" {
		return errors.New("missing isolated launcher profile")
	}
	i := slices.IndexFunc(catalog, func(m proto.ProviderModel) bool { return m.ID == id })
	if i < 0 {
		return errors.New("invalid_model")
	}
	m := catalog[i]
	pinned := map[string]string{
		"CLAUDE_CONFIG_DIR":                        dir,
		"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC": "1",
		"CLAUDE_CODE_DISABLE_REFUSAL_FALLBACK":     "1",
		"CLAUDE_CODE_SUBAGENT_MODEL_FORCE":         "1",
		"ENABLE_TOOL_SEARCH":                       "0",
	}
	for _, key := range []string{"ANTHROPIC_MODEL", "ANTHROPIC_DEFAULT_OPUS_MODEL", "ANTHROPIC_DEFAULT_SONNET_MODEL", "ANTHROPIC_DEFAULT_HAIKU_MODEL", "ANTHROPIC_DEFAULT_FABLE_MODEL", "ANTHROPIC_SMALL_FAST_MODEL", "CLAUDE_CODE_SUBAGENT_MODEL"} {
		pinned[key] = id
	}
	if m.ContextWindow > 0 {
		pinned["CLAUDE_CODE_MAX_CONTEXT_TOKENS"] = strconv.Itoa(m.ContextWindow)
		pinned["CLAUDE_CODE_AUTO_COMPACT_WINDOW"] = strconv.Itoa(m.ContextWindow)
	}
	if m.MaxOutputTokens > 0 {
		pinned["CLAUDE_CODE_MAX_OUTPUT_TOKENS"] = strconv.Itoa(m.MaxOutputTokens)
		pinned["PERSONA_MAX_OUTPUT_TOKENS"] = strconv.Itoa(m.MaxOutputTokens)
	}
	*env = slices.DeleteFunc(*env, func(kv string) bool { k, _, _ := strings.Cut(kv, "="); _, ok := pinned[k]; return ok })
	for k, v := range pinned {
		*env = append(*env, k+"="+v)
	}
	return nil
}
