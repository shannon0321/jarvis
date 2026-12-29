package assistant

import (
	"cmp"
	"context"
	"net/url"
	"slices"
	"strconv"
	"strings"

	modeldomain "github.com/shannon0321/jarvis/server/internal/assistant/models"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/modelcatalog"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// foldModels is a launcher's /model list (in its order) with the rows that run the same model with the same context
// window on it folded into one row, at its first member's place. The Default row stays as it is: it sends no model and
// follows the launcher's configuration. The folded row's ID is the concrete model when concrete (a Persona-managed
// provider whose gateway is not Anthropic's API: a pick then sends a model ID the gateway serves, not a tier alias),
// else its first member's; its name the first member's own (not an ID), its efforts and speeds the first member's that
// has any. Every other spelling of its members (IDs and what they resolve to) is in Aliases, and still picks it
// (listsModel). declared: the context windows the provider gives its models (none for a launcher
// Persona does not manage). Rows are never folded across routes ("kiro/x" and "x" are different IDs) or windows.
func foldModels(models []proto.AgentModel, concrete bool, declared []proto.ProviderModel, rules proto.CatalogAliasFold) []proto.AgentModel {
	members := map[string][]int{}
	var order []string
	for i, m := range models {
		k, ok := modelFoldKey(m, declared, rules)
		if !ok {
			continue
		}
		if _, seen := members[k]; !seen {
			order = append(order, k)
		}
		members[k] = append(members[k], i)
	}
	folded := map[int]proto.AgentModel{} // a group's row, at its first member's index
	gone := map[int]bool{}
	for _, k := range order {
		if at := members[k]; len(at) > 1 {
			folded[at[0]] = foldedRow(models, at, concrete)
			for _, i := range at[1:] {
				gone[i] = true
			}
		}
	}
	if len(gone) == 0 {
		return models
	}
	out := make([]proto.AgentModel, 0, len(models)-len(gone))
	for i, m := range models {
		if row, ok := folded[i]; ok {
			out = append(out, row)
		} else if !gone[i] {
			out = append(out, m)
		}
	}
	return out
}

// modelFoldKey is what a row runs on its launcher: the model (what an alias resolves to, without "[1m]") and the
// context window it runs with (the provider's declared one, else 1M for a "[1m]" name, else 0: Claude Code's own).
// false for a row that never folds: the Default row, a typed ID, one with no ID, an unfoldedAliases one.
func modelFoldKey(m proto.AgentModel, declared []proto.ProviderModel, rules proto.CatalogAliasFold) (string, bool) {
	alias, _ := strings.CutSuffix(strings.ToLower(m.ID), rules.WindowSuffix)
	if m.ID == "" || m.Default || m.Custom || slices.Contains(rules.KeepSeparate, alias) {
		return "", false
	}
	id := m.Resolved
	if id == "" {
		id = m.ID
	}
	base, marked := strings.CutSuffix(id, rules.WindowSuffix)
	w := 0
	for _, pm := range declared {
		if pm.ID == id || pm.ID == base {
			w = pm.ContextWindow
			break
		}
	}
	// a provider's model over 200K runs as "<id>[1m]" with its own window (node sdkModel), so both spellings count it;
	// a "[1m]" name counts 1M whatever is declared below that
	if marked && w <= rules.StandardWindow {
		w = rules.ExtendedWindow
	}
	return base + "\x00" + strconv.Itoa(w), true
}

// foldedRow is the one row for models[at...] (foldModels).
func foldedRow(models []proto.AgentModel, at []int, concrete bool) proto.AgentModel {
	row := models[at[0]]
	row.Aliases = nil
	id := row.ID
	if concrete {
		// a member that runs as itself (a gateway's or the provider's own entry), else what the aliases resolve to
		id = ""
		for _, i := range at {
			if m := models[i]; m.Resolved == "" {
				if _, alias := modeldomain.APITierAliasKey(m.ID); !alias {
					id = m.ID
					break
				}
			}
		}
		id = cmp.Or(id, row.Resolved, row.ID)
	}
	row.ID = id
	if row.Resolved == id {
		row.Resolved = ""
	}
	row.Name = id
	for _, i := range at {
		if m := models[i]; m.Name != "" && m.Name != m.ID {
			row.Name = m.Name
			break
		}
	}
	for _, i := range at {
		if m := models[i]; len(row.Efforts) == 0 && len(m.Efforts) > 0 {
			row.Efforts, row.DefaultEffort = m.Efforts, m.DefaultEffort
		}
		if m := models[i]; len(row.ServiceTiers) == 0 && len(m.ServiceTiers) > 0 {
			row.ServiceTiers, row.Speeds = m.ServiceTiers, m.Speeds
		}
	}
	seen := map[string]bool{row.ID: true, row.Resolved: true}
	add := func(v string) {
		if v != "" && !seen[v] {
			seen[v] = true
			row.Aliases = append(row.Aliases, v)
		}
	}
	for _, i := range at {
		add(models[i].ID)
		for _, a := range models[i].Aliases {
			add(a)
		}
	}
	for _, i := range at {
		add(models[i].Resolved)
	}
	return row
}

// routeNames tells apart the rows of one list that still read the same after foldModels: one whose ID goes through a
// route of the gateway ("kiro/claude-opus-5-5", the text before its "/") says that route after its name ("Opus 5.5
// (kiro)"); the one without a route keeps the plain name. The Default row is left as it is.
func routeNames(models []proto.AgentModel, lang i18n.Lang) {
	names := map[string]map[string]bool{}
	for _, m := range models {
		if m.Default {
			continue
		}
		if names[m.Name] == nil {
			names[m.Name] = map[string]bool{}
		}
		names[m.Name][m.ID] = true
	}
	for i, m := range models {
		if m.Default || len(names[m.Name]) < 2 {
			continue
		}
		if route, _, ok := strings.Cut(m.ID, "/"); ok && route != "" {
			models[i].Name = mc(lang, "model_route_name", i18n.Args{"name": m.Name, "route": route})
		}
	}
}

// oneRowPerModel is res's list folded (foldModels) and told apart (routeNames) for launcher name.
func (s *Service) oneRowPerModel(ctx context.Context, name string, res proto.LauncherModels) proto.LauncherModels {
	rules := modelcatalog.ForLauncher(name, res.Agent).Catalog.FoldAliases
	if rules == nil || len(res.Models) < 2 {
		return res
	}
	var declared []proto.ProviderModel
	concrete := false
	// A Messages API provider (kind api) is started as Claude Code too (with its address and key, as for the main
	// chat), so its /model list carries the same tier alias rows.
	if l, ok := s.managedNamed(ctx, name); ok && (l.Kind != "api" || messagesAPI(l.API)) {
		declared = l.Models
		base, err := url.Parse(strings.TrimSpace(s.effectiveBaseURL(l, *rules)))
		concrete = err != nil || !strings.EqualFold(base.Hostname(), rules.NativeHost)
	}
	res.Models = foldModels(res.Models, concrete, declared, *rules)
	routeNames(res.Models, s.requestCtxLang(ctx))
	return res
}

// effectiveBaseURL is the provider URL after applying the declared environment override.
func (s *Service) effectiveBaseURL(l storedLauncher, rules proto.CatalogAliasFold) string {
	base := l.LaunchBaseURL()
	if l.EnvSealed != "" {
		if env, err := s.openKey(l.EnvSealed); err == nil {
			if v, ok := modeldomain.EnvValue(env, rules.BaseURLEnv); ok {
				base = v
			}
		}
	}
	if base == "" {
		return "https://" + rules.NativeHost
	}
	return base
}
