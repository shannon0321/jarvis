package models

import (
	"cmp"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// APITierAliases lists the Claude Code tier aliases a model field can hold (the picker offers them for a launcher's CLI,
// whose node resolves them through ANTHROPIC_DEFAULT_*_MODEL, node/launcherenv.go resolveTier), and which of a
// launcher's tier fields each runs. As on a computer (node's providerEnv), haiku falls back to the small model and
// best runs what opus does (Claude Code 2.1.321); opusplan is opus's tier too.
func APITierAliases() []string {
	return []string{"opus", "best", "opusplan", "sonnet", "haiku", "fable"}
}

func apiTierModel(l proto.ManagedLauncher, alias string) string {
	switch alias {
	case "opus", "best", "opusplan":
		return l.OpusModel
	case "sonnet":
		return l.SonnetModel
	case "haiku":
		return cmp.Or(l.HaikuModel, l.SmallModel)
	case "fable":
		return l.FableModel
	}
	return ""
}

// APITierAliasKey identifies an API tier alias ("Sonnet", "opus[1m]" alike), and whether it has one.
func APITierAliasKey(m string) (string, bool) {
	k := strings.ToLower(strings.TrimSpace(m))
	k = strings.TrimSuffix(k, "[1m]")
	return k, slices.Contains(APITierAliases(), k)
}

// ResolveAPITierAlias is model as a direct API call to l's gateway sends it (#9165): a tier alias becomes the model
// l's tier field names, since no gateway serves a model called "sonnet"; any other model as it is. A tier alias l
// names no model for (or names another alias for) is an error, not a request the gateway refuses with a vague 4xx.
func ResolveAPITierAlias(l proto.ManagedLauncher, model string) (string, error) {
	k, ok := APITierAliasKey(model)
	if !ok {
		return model, nil
	}
	if v := strings.TrimSpace(apiTierModel(l, k)); v != "" {
		if _, alias := APITierAliasKey(v); !alias {
			return v, nil
		}
	}
	return "", i18n.Err("assistant-models.err_tier_alias_unresolved", i18n.Args{"model": model, "provider": l.Name})
}
