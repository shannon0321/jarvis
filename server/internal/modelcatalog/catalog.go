package modelcatalog

import (
	"cmp"
	_ "embed"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Leave time for wrapper startup and native discovery, then for launcher
// resolution, the node RPC round trip and the Manager's HTTP response.
const (
	ProbeTimeout       = 40 * time.Second
	NodeReadTimeout    = ProbeTimeout + 3*time.Second
	NodeRPCReadTimeout = NodeReadTimeout + time.Second
	ManagerReadTimeout = NodeRPCReadTimeout + time.Second
)

type Policy proto.CatalogPolicy

type CatalogSpec = proto.CatalogSpec
type Source = proto.CatalogSource

type Profile struct {
	DisplayName  string `json:"display_name"`
	Catalog      Policy
	Spec         CatalogSpec
	ContextRules []ContextRule
}

type profileDeclaration struct {
	DisplayName  string        `json:"display_name"`
	Spec         *CatalogSpec  `json:"catalog"`
	ContextRules []ContextRule `json:"context_rules"`
}

// ContextRule projects the engine's versioned evidence onto matching native rows.
type ContextRule struct {
	Pattern      string                       `json:"pattern,omitempty"`
	NativeOnly   bool                         `json:"native_only,omitempty"`
	WindowSuffix bool                         `json:"window_suffix,omitempty"`
	Capability   proto.ModelContextCapability `json:"capability"`
	matcher      *regexp.Regexp
}

func (r ContextRule) Matches(row proto.AgentModel) bool {
	id := cmp.Or(row.Resolved, row.ID)
	return r.matcher == nil || r.matcher.MatchString(id) ||
		row.Family != "" && r.matcher.MatchString(row.Family) ||
		row.Series != nil && r.matcher.MatchString(row.Series.Key)
}

//go:embed engines.json
var enginesJSON []byte

var profiles = func() map[string]profileDeclaration {
	var entries map[string]profileDeclaration
	if err := json.Unmarshal(enginesJSON, &entries); err != nil {
		panic(err)
	}
	for id, profile := range entries {
		for i := range profile.ContextRules {
			rule := &profile.ContextRules[i]
			if rule.Pattern != "" {
				rule.matcher = regexp.MustCompile(rule.Pattern)
			}
		}
		if profile.Spec != nil && profile.Spec.Policy != nil {
			if err := Policy(*profile.Spec.Policy).validate(); err != nil {
				panic(fmt.Errorf("%s: %w", id, err))
			}
		}
	}
	return entries
}()

func Builtin(id string) Profile { return ForLauncher(id, id) }

// ForLauncher inherits the engine's catalog when the launcher's profile does not declare one.
func ForLauncher(name, engine string) Profile {
	entry := profiles[name]
	out := Profile{DisplayName: entry.DisplayName, ContextRules: entry.ContextRules}
	if len(out.ContextRules) == 0 {
		out.ContextRules = profiles[engine].ContextRules
	}
	if spec := cmp.Or(entry.Spec, profiles[engine].Spec); spec != nil {
		out.Spec = *spec
	}
	if engineSpec := profiles[engine].Spec; out.Spec.Policy == nil && engineSpec != nil {
		out.Spec.Policy = engineSpec.Policy
	}
	if out.Spec.Policy != nil {
		out.Catalog = Policy(*out.Spec.Policy)
	}
	if out.Spec.Source.Kind == "" {
		out.Spec.Source.Kind = "protocol"
	}
	return out
}

func (p Policy) Configured() bool {
	return p.ProviderPresets || p.FoldAliases != nil || p.CollapseNamedAliases || p.SeriesRules != nil || p.CompactNames != nil || p.DefaultEfforts != nil ||
		p.DefaultEffort != "" || p.EffortVariantSuffixes != nil || p.VariantSeparator != "" || len(p.ExplicitOnly) > 0
}

func DisplayName(launcher, engine, reported string) string {
	if reported != "" && reported != launcher {
		return reported
	}
	return cmp.Or(ForLauncher(launcher, engine).DisplayName, reported)
}

// Project applies the same picker contract to node and manager catalogs. Ordered rows may already represent variants. A
// catalog leaves with a name, a wrapper's with its own id: the engine's projection after it would call it after the engine,
// and with it every wrapper of one computer.
func Project(launcher string, catalog proto.LauncherModels) proto.LauncherModels {
	return ForLauncher(launcher, catalog.Agent).Catalog.Project(launcher, catalog)
}

func (policy Policy) Project(launcher string, catalog proto.LauncherModels) proto.LauncherModels {
	catalog.DisplayName = cmp.Or(DisplayName(launcher, catalog.Agent, catalog.DisplayName), launcher)
	if len(catalog.Models) == 0 {
		return catalog
	}
	if !catalog.CatalogOrder {
		catalog.Models = policy.Normalize(catalog.Models)
		catalog.CatalogOrder = true
	} else {
		catalog.Models = slices.Clone(catalog.Models)
		for i, model := range catalog.Models {
			catalog.Models[i] = orderModelEfforts(model)
		}
		catalog.Models = policy.collapseAliases(catalog.Models)
		applySeries(catalog.Models, policy.SeriesRules, true)
	}
	for _, pattern := range policy.ExplicitOnly {
		re, err := regexp.Compile(pattern)
		if err != nil {
			continue
		}
		for i := range catalog.Models {
			row := &catalog.Models[i]
			row.ExplicitOnly = row.ExplicitOnly || re.MatchString(row.ID) || re.MatchString(row.Resolved)
		}
	}
	catalog.SupportsStartEffort = catalog.Locked == "" && (catalog.SupportsStartEffort || slices.ContainsFunc(catalog.Models, func(m proto.AgentModel) bool { return len(m.Efforts) > 0 }))
	return catalog
}

func (p Policy) RequiresExplicit(ids ...string) bool {
	for _, pattern := range p.ExplicitOnly {
		for _, id := range ids {
			if matched, _ := regexp.MatchString(pattern, id); matched {
				return true
			}
		}
	}
	return false
}

// TypedModel reports the declared capability, including its legacy engine default.
func TypedModel(res proto.LauncherModels) bool {
	if res.Locked != "" {
		return false
	}
	allowed := cmp.Or(res.AllowTypedModel, Builtin(res.Agent).Spec.AllowTypedModel)
	return allowed != nil && *allowed
}

func (p Policy) SupportsEffort() bool {
	return len(p.DefaultEfforts) != 0 || len(p.EffortVariantSuffixes) != 0
}

// validate checks the rules in an embedded policy.
func (p Policy) validate() error {
	for _, rule := range p.SeriesRules {
		if _, err := regexp.Compile(rule.Pattern); err != nil {
			return err
		}
	}
	for _, rule := range p.CompactNames {
		if _, err := regexp.Compile(rule.Pattern); err != nil {
			return err
		}
	}
	for _, pattern := range p.ExplicitOnly {
		if _, err := regexp.Compile(pattern); err != nil {
			return err
		}
	}
	for _, levels := range [][]string{p.DefaultEfforts, p.EffortVariantSuffixes} {
		for _, level := range levels {
			if !slices.Contains(proto.CodexEffortLevels, level) && !slices.Contains(proto.EffortLevels, level) {
				return fmt.Errorf("unknown model catalog effort %q", level)
			}
		}
	}
	if p.DefaultEffort != "" && !slices.Contains(p.DefaultEfforts, p.DefaultEffort) {
		return fmt.Errorf("default_effort must be in default_efforts")
	}
	return nil
}

// GatewayEfforts fills effort metadata only for a model sourced from a generic provider catalog.
func (p Policy) GatewayEfforts(model proto.AgentModel) proto.AgentModel {
	if len(model.Variants) == 0 && len(p.DefaultEfforts) != 0 {
		choices := Efforts(model.Efforts)
		if len(choices) == 0 || slices.Equal(choices, []string{"low"}) {
			model.Efforts = p.DefaultEfforts
			if len(choices) != 0 || !slices.Contains(model.Efforts, model.DefaultEffort) {
				model.DefaultEffort = p.DefaultEffort
			}
		}
	}
	return orderModelEfforts(model)
}

// ProviderModel reads the provider's full catalog metadata, including levels outside a legacy projection.
func (p Policy) ProviderModel(model proto.ProviderModel) proto.AgentModel {
	row := proto.AgentModel{ID: model.ID, Name: cmp.Or(model.Name, model.ID), Price: model.Price}
	if model.ContextWindow > 0 && model.MaxOutputTokens > 0 {
		row.Description = strconv.Itoa(model.ContextWindow) + " / " + strconv.Itoa(model.MaxOutputTokens)
	}
	if !model.NoEffort {
		row.Efforts, row.DefaultEffort = model.AllEfforts, model.DefaultEffort
		if len(row.Efforts) == 0 {
			row.Efforts = model.Efforts
		}
		return p.GatewayEfforts(row)
	}
	return row
}

// Declared returns the owner's approved snapshot of a gateway catalog. Native
// aliases and remembered custom IDs cannot extend a closed list.
func Declared(l proto.ManagedLauncher) proto.LauncherModels {
	p := ForLauncher(l.Name, l.AgentType()).Catalog
	res := proto.LauncherModels{Agent: l.AgentType(), SupportsStartModel: true, CatalogOrder: true, AllowTypedModel: new(false)}
	for _, pm := range l.Models {
		m := p.ProviderModel(pm)
		m.Default = pm.ID == l.Model
		m.ExplicitOnly = p.RequiresExplicit(m.ID)
		res.Models = append(res.Models, m)
		res.SupportsStartEffort = res.SupportsStartEffort || len(m.Efforts) > 0
	}
	return res
}

// AllowsEffort reports whether model on managed launcher l accepts the requested effort level.
// An empty or "auto" effort is always accepted; models not listed in l.Models stay permissive.
func AllowsEffort(l proto.ManagedLauncher, model, effort string) bool {
	if effort == "" || effort == "auto" {
		return true
	}
	id := cmp.Or(model, l.Model)
	for _, m := range l.Models {
		if m.ID == id {
			return !m.NoEffort && (len(m.Efforts) == 0 || slices.Contains(m.Efforts, effort))
		}
	}
	return true
}

// Accepts is the one rule for a thinking level named for a launcher that starts engine, wherever somebody names one: a
// start, a tier, a schedule, a setting, a message. It takes a level the CLI declares and one its catalog lists (listed:
// the launcher's models' or the session's), so that a level a CLI adds needs no list of ours to be widened. engine "":
// nobody can say which CLI it is, and any level that some CLI or API has will do. "auto", with which a running session
// goes back to its model's own level, names none.
func Accepts(engine string, listed []string, effort string) bool {
	if effort == "" || slices.Contains(listed, effort) {
		return true
	}
	if engine == "" {
		return slices.Contains(proto.EffortWords, effort)
	}
	e, _ := harnesspolicy.EngineOf(engine)
	return slices.Contains(e.EffortLevels(), effort)
}

// LevelWord says whether effort can name a level at all, for a check that does not know the launcher's computer; whether
// that launcher takes it is Accepts' to say, where it is known.
func LevelWord(effort string) bool {
	return effort == "" || effort != "auto" && proto.ValidModelID(effort)
}

// KnownEffort identifies the baseline accepted by older peers before per-model metadata was available.
func KnownEffort(effort string) bool {
	return effort == "" || effort == "auto" || slices.Contains(proto.EffortWords, effort)
}

// Efforts orders known levels by strength and retains the adapter's order for new levels.
func Efforts(levels []string) []string {
	out := slices.DeleteFunc(slices.Clone(levels), func(level string) bool {
		return level == "none" || strings.TrimSpace(level) == ""
	})
	rank := func(level string) int {
		if i := slices.Index(proto.EffortWords, level); i >= 0 {
			return i
		}
		return len(proto.EffortWords)
	}
	slices.SortStableFunc(out, func(a, b string) int { return cmp.Compare(rank(a), rank(b)) })
	seen := make(map[string]bool, len(out))
	return slices.DeleteFunc(out, func(level string) bool {
		repeated := seen[level]
		seen[level] = true
		return repeated
	})
}

func orderModelEfforts(model proto.AgentModel) proto.AgentModel {
	model.Efforts = Efforts(model.Efforts)
	if model.DefaultEffort == "none" {
		model.DefaultEffort = ""
	}
	return model
}

type variant struct {
	base, name, effort string
}

// VariantEffortOf reports the effort suffix encoded in a native model ID or display name.
func (p Policy) VariantEffortOf(m proto.AgentModel) string {
	return p.variant(m).effort
}

func (p Policy) variant(m proto.AgentModel) variant {
	separator := cmp.Or(p.VariantSeparator, "-")
	lowerID := strings.ToLower(m.ID)
	name := strings.TrimSpace(cmp.Or(m.Name, m.ID))
	lowerName := strings.ToLower(name)
	for _, effort := range p.EffortVariantSuffixes {
		idSuffix, labelSuffix := separator+effort, " ("+effort+")"
		idMatch := strings.HasSuffix(lowerID, idSuffix) && len(m.ID) > len(idSuffix)
		labelMatch := strings.HasSuffix(lowerName, labelSuffix) && len(name) > len(labelSuffix)
		if idMatch || labelMatch {
			base := strings.TrimSpace(strings.TrimSuffix(lowerName, labelSuffix))
			if idMatch {
				base = m.ID[:len(m.ID)-len(idSuffix)]
			}
			if labelMatch {
				name = strings.TrimSpace(name[:len(name)-len(labelSuffix)])
			} else if strings.EqualFold(m.ID, name) {
				name = base
			}
			return variant{base, name, effort}
		}
	}
	return variant{}
}

// Normalize preserves the adapter's ordering and collapses declared variants around a native launch ID.
func (p Policy) Normalize(native []proto.AgentModel) []proto.AgentModel {
	if len(p.EffortVariantSuffixes) == 0 {
		out := slices.Clone(native)
		for i, model := range out {
			out[i] = orderModelEfforts(model)
		}
		out = p.collapseAliases(out)
		applySeries(out, p.SeriesRules, false)
		applyCompactNames(out, p.CompactNames)
		return out
	}
	type family struct {
		row      int
		ids      []string
		primary  bool
		variants map[string]string
	}
	out := make([]proto.AgentModel, 0, len(native))
	groups := make(map[string]*family)
	bare := make(map[string]proto.AgentModel)
	parameters := make(map[string]bool)
	for _, model := range native {
		if len(model.Efforts) != 0 || len(model.Variants) != 0 {
			parameters[model.ID] = true
		}
	}
	for _, model := range native {
		v := p.variant(model)
		if v.effort == "" || parameters[model.ID] || parameters[v.base] {
			bare[model.ID] = model
			out = append(out, orderModelEfforts(model))
			continue
		}
		group := groups[v.base]
		if group == nil {
			group = &family{row: len(out), variants: make(map[string]string)}
			groups[v.base] = group
			out = append(out, model)
		}
		if _, exists := group.variants[v.effort]; !exists || model.Default {
			group.variants[v.effort] = model.ID
		}
		group.ids = append(group.ids, model.ID)
		group.primary = group.primary || !model.Secondary
		row := &out[group.row]
		if row.ID == model.ID || model.Default {
			*row = model
			row.Name = v.name
			row.DefaultEffort = v.effort
		}
	}
	for base, group := range groups {
		row := &out[group.row]
		if plain, exists := bare[base]; exists {
			plain.Default = plain.Default || row.Default
			plain.DefaultEffort = cmp.Or(plain.DefaultEffort, row.DefaultEffort)
			*row = plain
		}
		row.Family = base
		row.Secondary = !group.primary && (bare[base].ID == "" || bare[base].Secondary)
		row.Variants = group.variants
		row.Efforts = nil
		row.Aliases = slices.Clone(row.Aliases)
		for _, id := range group.ids {
			if id != row.ID && !slices.Contains(row.Aliases, id) {
				row.Aliases = append(row.Aliases, id)
			}
		}
		for _, level := range p.EffortVariantSuffixes {
			if id := group.variants[level]; id != "" {
				row.Efforts = append(row.Efforts, level)
			}
		}
	}
	out = slices.DeleteFunc(out, func(row proto.AgentModel) bool {
		return row.Family == "" && groups[row.ID] != nil
	})
	out = p.collapseAliases(out)
	applySeries(out, p.SeriesRules, false)
	applyCompactNames(out, p.CompactNames)
	return out
}

func (p Policy) collapseAliases(models []proto.AgentModel) []proto.AgentModel {
	if !p.CollapseNamedAliases {
		return models
	}
	seen := make(map[string]int, len(models))
	out := make([]proto.AgentModel, 0, len(models))
	for _, row := range models {
		label := strings.ToLower(strings.Join(strings.Fields(cmp.Or(row.Name, row.ID)), " "))
		if index, found := seen[label]; found {
			first, alias := out[index], row
			if (len(first.Variants) == 0 || len(alias.Variants) == 0) && !slices.Equal(first.Efforts, alias.Efforts) {
				out = append(out, row)
				continue
			}
			canonical := strings.ReplaceAll(label, " ", "-")
			rank := func(m proto.AgentModel) int {
				switch {
				case m.Default:
					return 3
				case strings.EqualFold(m.ID, canonical) || strings.EqualFold(m.Family, canonical):
					return 2
				case !m.Secondary:
					return 1
				}
				return 0
			}
			if rank(alias) > rank(first) {
				first, alias = alias, first
			}
			first.Secondary = first.Secondary && alias.Secondary
			first.Aliases = slices.Clone(first.Aliases)
			for _, id := range append([]string{alias.ID, alias.Family}, alias.Aliases...) {
				if id != "" && id != first.ID && id != first.Family && !slices.Contains(first.Aliases, id) {
					first.Aliases = append(first.Aliases, id)
				}
			}
			if len(first.Variants) != 0 && len(alias.Variants) != 0 {
				variants := maps.Clone(alias.Variants)
				maps.Copy(variants, first.Variants)
				first.Variants = variants
				first.Efforts = Efforts(append(slices.Clone(first.Efforts), alias.Efforts...))
				first.DefaultEffort = cmp.Or(first.DefaultEffort, alias.DefaultEffort)
			}
			out[index] = first
		} else {
			seen[label] = len(out)
			out = append(out, row)
		}
	}
	return out
}

// ResolveNativeModel reverses the catalog projection. It accepts native rows or
// rows already folded by the adapter, and requires the selection to be offered.
func ResolveNativeModel(rows []proto.AgentModel, policy Policy, model, effort string) (id, parameter string, ok bool) {
	if !slices.ContainsFunc(rows, func(row proto.AgentModel) bool { return len(row.Variants) != 0 }) {
		rows = policy.Normalize(rows)
	}
	if effort == "auto" {
		effort = ""
	}
	if id, parameter, _, ok = resolve(rows, model, effort); ok {
		return id, parameter, true
	}
	return policy.resolveFallbackVariant(rows, model, effort)
}

func (p Policy) resolveFallbackVariant(rows []proto.AgentModel, model, effort string) (id, parameter string, ok bool) {
	if len(p.EffortVariantSuffixes) == 0 {
		return "", "", false
	}
	v := p.variant(proto.AgentModel{ID: model, Name: model})
	if v.effort != "" && effort != "" && effort != v.effort {
		if id, parameter, _, ok := resolve(rows, v.base, effort); ok {
			return id, parameter, true
		}
		if len(p.DefaultEfforts) == 0 && KnownEffort(effort) {
			if row, found := matchFamilyOrCollapsedRow(rows, v.base); found && len(row.Variants) == 0 && len(row.Efforts) == 0 {
				return row.ID, "", true
			}
		}
		return "", "", false
	}
	if v.effort != "" {
		if row, found := matchFamilyOrCollapsedRow(rows, v.base); found {
			if len(row.Variants) != 0 {
				if clamped := clampVariantID(row, v.effort); clamped != "" {
					return clamped, "", true
				}
			} else if len(p.DefaultEfforts) == 0 && len(row.Efforts) == 0 {
				return row.ID, "", true
			}
		}
		return "", "", false
	}
	if len(p.DefaultEfforts) == 0 && KnownEffort(effort) {
		if row, found := matchFamilyOrCollapsedRow(rows, model); found && len(row.Variants) == 0 && len(row.Efforts) == 0 {
			return row.ID, "", true
		}
	}
	return "", "", false
}

func matchFamilyOrCollapsedRow(rows []proto.AgentModel, target string) (proto.AgentModel, bool) {
	slug := func(s string) string {
		return strings.ReplaceAll(strings.ToLower(strings.Join(strings.Fields(s), " ")), " ", "-")
	}
	want := slug(target)
	for _, row := range rows {
		if target == "" {
			if row.Default {
				return row, true
			}
			continue
		}
		if strings.EqualFold(row.ID, target) || strings.EqualFold(row.Family, target) ||
			slices.ContainsFunc(row.Aliases, func(a string) bool { return strings.EqualFold(a, target) }) ||
			want != "" && row.Name != "" && slug(row.Name) == want {
			return row, true
		}
	}
	return proto.AgentModel{}, false
}

func clampVariantID(row proto.AgentModel, targetEffort string) string {
	levels := row.Efforts
	if len(levels) == 0 {
		levels = Efforts(slices.Collect(maps.Keys(row.Variants)))
	}
	want := slices.Index(proto.EffortWords, targetEffort)
	best := ""
	for _, level := range levels {
		id := row.Variants[level]
		if id == "" {
			continue
		}
		if best == "" {
			best = id
		}
		if got := slices.Index(proto.EffortWords, level); want < 0 || got >= 0 && got <= want {
			best = id
		}
	}
	return cmp.Or(best, row.ID)
}

func resolve(rows []proto.AgentModel, model, effort string) (id, parameter string, found, ok bool) {
	for _, row := range rows {
		variantID := VariantEffort([]proto.AgentModel{row}, model) != ""
		if model == "" && !row.Default || model != "" && row.ID != model && row.Family != model && !variantID && !slices.Contains(row.Aliases, model) {
			continue
		}
		if len(row.Variants) != 0 {
			if effort != "" {
				id = row.Variants[effort]
				return id, "", true, id != ""
			}
			if variantID {
				return model, "", true, true
			}
			return row.ID, "", true, true
		}
		if effort != "" && !slices.Contains(row.Efforts, effort) {
			return "", "", true, false
		}
		return row.ID, effort, true, true
	}
	return "", "", false, false
}

// VariantEffort is the setting carried by a concrete model ID.
func VariantEffort(rows []proto.AgentModel, id string) string {
	for _, row := range rows {
		for effort, native := range row.Variants {
			if native == id {
				return effort
			}
		}
	}
	return ""
}
