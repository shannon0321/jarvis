package catalogsrc

import (
	"cmp"
	"context"
	"net/url"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/modelcatalog"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// contextCapabilities overlays exact native model declarations, then checks
// their evidence against the resolved launcher binary.
func (r Reader) contextCapabilities(ctx context.Context, catalog *proto.LauncherModels, spec modelcatalog.CatalogSpec) {
	declarations := spec.ContextModels
	var fold *proto.CatalogAliasFold
	if spec.Policy != nil {
		fold = spec.Policy.FoldAliases
	}
	native := false
	if fold != nil && fold.BaseURLEnv != "" && r.deps.ContextEndpoint != nil &&
		slices.ContainsFunc(r.deps.ContextRules, func(rule modelcatalog.ContextRule) bool { return rule.NativeOnly }) {
		endpoint, err := r.deps.ContextEndpoint(ctx, fold.BaseURLEnv)
		u, _ := url.Parse(endpoint)
		native = err == nil && (endpoint == "" || u != nil && strings.EqualFold(u.Hostname(), fold.NativeHost))
	}
	var version string
	probed := false
	for i := range catalog.Models {
		row := &catalog.Models[i]
		cap := row.ContextCapability
		if declaration, ok := declarations[row.Resolved]; ok {
			cap = &declaration
		}
		if declaration, ok := declarations[row.ID]; ok {
			cap = &declaration
		}
		if cap == nil {
			cap = contextRuleFor(*row, catalog.Models, r.deps.ContextRules, fold, native)
			if cap == nil {
				continue
			}
		}
		value := *cap
		if r.deps.SupportsContext != nil && !r.deps.SupportsContext(value) {
			value.Evidence, value.Reason = "", contextpolicy.Unsupported
			row.ContextCapability = &value
			continue
		}
		if value.Version != "" && !probed {
			probed = true
			if r.deps.Exec != nil {
				raw, err := r.deps.Exec(ctx, []string{"--version"}, nil)
				if err == nil {
					for _, field := range strings.Fields(string(raw)) {
						field = strings.TrimPrefix(field, "v")
						if field != "" && field[0] >= '0' && field[0] <= '9' && strings.Count(field, ".") >= 2 {
							version = field
							break
						}
					}
				}
			}
		}
		if value.Version != "" && version != value.Version {
			value.Evidence, value.Reason = "", "launcher_version_unverified"
		}
		row.ContextCapability = &value
	}
}

func contextRuleFor(row proto.AgentModel, rows []proto.AgentModel, rules []modelcatalog.ContextRule, fold *proto.CatalogAliasFold, native bool) *proto.ModelContextCapability {
	for _, rule := range rules {
		if rule.NativeOnly && !native || !rule.Matches(row) {
			continue
		}
		capability := rule.Capability
		if rule.WindowSuffix && fold != nil && fold.WindowSuffix != "" && fold.ExtendedWindow > 0 {
			suffix := fold.WindowSuffix
			id := cmp.Or(row.ID, row.Resolved)
			base := strings.TrimSuffix(id, suffix)
			extended := base + suffix
			if offeredContextVariant(row, rows, extended) {
				if offeredContextVariant(row, rows, base) {
					capability.Windows = append(capability.Windows, proto.ContextWindowChoice{Tokens: capability.DefaultWindowTokens, NativeModel: base})
				}
				capability.Windows = append(capability.Windows, proto.ContextWindowChoice{Tokens: fold.ExtendedWindow, NativeModel: extended})
				if id == extended {
					capability.DefaultWindowTokens = fold.ExtendedWindow
				}
			}
		}
		return &capability
	}
	return nil
}

func offeredContextVariant(row proto.AgentModel, rows []proto.AgentModel, id string) bool {
	return contextpolicy.MatchesModel(row, id) ||
		slices.ContainsFunc(rows, func(other proto.AgentModel) bool { return contextpolicy.MatchesModel(other, id) })
}
