package models

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/models/importenv"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// DefaultRCFile is the label used for aliases reported by older nodes.
const DefaultRCFile = "~/.zshrc"

// ShellAlias is one alias launchers.zshrc returns; File is the shell file's label ("" from an older node: ~/.zshrc).
type ShellAlias struct {
	Alias   string            `json:"alias"`
	Env     map[string]string `json:"env"`
	Args    []string          `json:"args,omitempty"`
	Command string            `json:"command"`
	File    string            `json:"file,omitempty"`
}

// ImportedProvider is one provider of the import Preview: the launcher it would save, without the key, headers and env.
type ImportedProvider struct {
	proto.ManagedLauncher
	HasKey bool `json:"has_key"`
	// HasEnv: it brings variables of the alias as its sealed env (EnvNames); SkippedEnv are the ones left out.
	HasEnv     bool                `json:"has_env"`
	EnvNames   []string            `json:"env_names,omitempty"`
	SkippedEnv []importenv.Skipped `json:"skipped_env,omitempty"`
	Aliases    []string            `json:"aliases"`
	// Existing: the stored provider it lands in: the same base URL and key; for a variant, also made from its alias.
	Existing string `json:"existing,omitempty"`
	// CreateAs: the name a provider it creates is saved under when that is not Name (the name is taken: the alias
	// itself is listed, AssignImportNames). Name stays what POST takes.
	CreateAs string         `json:"create_as,omitempty"`
	Sources  []ImportSource `json:"sources"` // one per alias, in Aliases' order
	// Differs: what the aliases of a group set differently, the model aside (importSettings' names); Variants: each
	// alias as its own provider, for a group of two or more.
	Differs  []string           `json:"differs,omitempty"`
	Variants []ImportedProvider `json:"variants,omitempty"`
}

// ImportGroup is a provider made of aliases, with its secrets (the manager's only), and each alias as a provider of
// its own (variants, for a group of two or more).
type ImportGroup struct {
	ImportedProvider
	key, headers, env string
	variants          []ImportGroup
}

// Preview is g as the Preview sends it.
func (g ImportGroup) Preview() ImportedProvider {
	p := g.ImportedProvider
	p.Variants = nil
	for _, v := range g.variants {
		p.Variants = append(p.Variants, v.ImportedProvider)
	}
	return p
}

// KnownProvider is a stored provider as the merge sees it: name, base URL, opened key and where it came from.
type KnownProvider struct{ name, baseURL, key, source string }

const ContextWindow1M = 1000000

// strip1M drops a model's "[1m]" suffix: the 1M context it asks for becomes the model's context window.
func strip1M(model string) (string, int) {
	if id, ok := strings.CutSuffix(strings.TrimSpace(model), "[1m]"); ok {
		return id, ContextWindow1M
	}
	return strings.TrimSpace(model), 0
}

var importNameBad = lazyre.New(`[^A-Za-z0-9_-]+`)

// importName is an alias name made a valid launcher name.
func ImportName(alias string) string {
	n := importNameBad.ReplaceAllString(alias, "-")
	// Not a valid name, or one taken (an alias named claude would stand in for Claude Code itself).
	if !ValidManagedLauncherName(n) {
		n = "zshrc_" + strings.TrimLeft(n, "-")
	}
	return n
}

func envInt(env map[string]string, k string) int {
	n, _ := strconv.Atoi(strings.TrimSpace(env[k]))
	return max(n, 0)
}

// MergeShellAliases turns machine's claude aliases into providers, one per base URL + key, in the order first seen:
// the first alias names it and gives its settings, every alias's ANTHROPIC_MODEL joins its models. A group of two or
// more also has each alias as a provider of its own (variants) and says what they set differently (Differs). Aliases
// without a base URL (plain Claude Code) and ones not running claude are skipped. known marks the ones already stored.
func MergeShellAliases(machine string, aliases []ShellAlias, known []KnownProvider) []ImportGroup {
	var out []ImportGroup
	for _, a := range aliases {
		if a.Command != "" && a.Command != "claude" {
			continue
		}
		base := proto.MessagesBaseURL(a.Env["ANTHROPIC_BASE_URL"]) // stored as a saved provider is (saveLauncher)
		if base == "" {
			continue
		}
		v := NewImportGroup(machine, a, base)
		i := slices.IndexFunc(out, func(g ImportGroup) bool { return g.BaseURL == base && g.key == v.key })
		if i < 0 {
			g := v
			g.Models, g.Aliases, g.Sources = slices.Clone(v.Models), slices.Clone(v.Aliases), slices.Clone(v.Sources)
			g.variants = []ImportGroup{v}
			out = append(out, g)
			continue
		}
		out[i].Aliases = append(out[i].Aliases, a.Alias)
		out[i].Sources = append(out[i].Sources, v.Sources...)
		for _, m := range v.Models {
			addImportedModel(&out[i].Models, m)
		}
		out[i].variants = append(out[i].variants, v)
	}
	for i := range out {
		if len(out[i].variants) < 2 {
			out[i].variants = nil
			continue
		}
		out[i].Differs = importDiffers(out[i].variants)
	}
	MatchImportGroups(out, known)
	return out
}

// NewImportGroup is alias a as a provider of its own: every setting of its env, its model as its models, the
// variables Persona has no field for as its env (importenv.Lines).
func NewImportGroup(machine string, a ShellAlias, base string) ImportGroup {
	env := a.Env
	key, auth := ImportKey(env)
	tier := func(k string) string { id, _ := strip1M(env[k]); return id }
	model, window := strip1M(env["ANTHROPIC_MODEL"])
	proxy, noProxy := importenv.Proxy(env)
	force := strings.TrimSpace(env["CLAUDE_CODE_SUBAGENT_MODEL_FORCE"])
	g := ImportGroup{key: key, headers: strings.TrimSpace(env["ANTHROPIC_CUSTOM_HEADERS"])}
	g.env, g.EnvNames, g.SkippedEnv = importenv.Lines(env)
	g.ManagedLauncher = proto.ManagedLauncher{
		Name: ImportName(a.Alias), BaseURL: base, Auth: auth, Model: model, Args: a.Args,
		OpusModel: tier("ANTHROPIC_DEFAULT_OPUS_MODEL"), SonnetModel: tier("ANTHROPIC_DEFAULT_SONNET_MODEL"),
		HaikuModel: tier("ANTHROPIC_DEFAULT_HAIKU_MODEL"), FableModel: tier("ANTHROPIC_DEFAULT_FABLE_MODEL"),
		SmallModel: tier("ANTHROPIC_SMALL_FAST_MODEL"), SubagentModel: tier("CLAUDE_CODE_SUBAGENT_MODEL"),
		SubagentForce:          force == "1" || strings.EqualFold(force, "true"),
		CustomModel:            strings.TrimSpace(env["ANTHROPIC_CUSTOM_MODEL_OPTION"]),
		CustomModelName:        strings.TrimSpace(env["ANTHROPIC_CUSTOM_MODEL_OPTION_NAME"]),
		CustomModelDescription: strings.TrimSpace(env["ANTHROPIC_CUSTOM_MODEL_OPTION_DESCRIPTION"]),
		Effort:                 strings.TrimSpace(env["CLAUDE_CODE_EFFORT_LEVEL"]),
		CompactWindow:          envInt(env, "CLAUDE_CODE_AUTO_COMPACT_WINDOW"), MaxContext: envInt(env, "CLAUDE_CODE_MAX_CONTEXT_TOKENS"),
		TimeoutMS: envInt(env, "API_TIMEOUT_MS"), Proxy: proxy, NoProxy: noProxy,
		HasHeaders: g.headers != "", Source: "zshrc:" + a.Alias + "@" + machine,
		// The alias makes its computer count as having a service of its own: skip would keep the provider off it.
		OwnService: proto.OwnServiceUse,
	}
	if model != "" {
		g.Models = []proto.ProviderModel{{ID: model, ContextWindow: window}}
	}
	g.HasKey, g.HasEnv, g.Aliases = key != "", g.env != "", []string{a.Alias}
	g.Sources = []ImportSource{{Alias: a.Alias, File: cmp.Or(a.File, DefaultRCFile)}}
	return g
}

// ImportKey is an alias's key and how it is sent: ANTHROPIC_AUTH_TOKEN (without "Bearer ") as bearer, else
// ANTHROPIC_API_KEY.
func ImportKey(env map[string]string) (key, auth string) {
	if token := strings.TrimSpace(env["ANTHROPIC_AUTH_TOKEN"]); token != "" {
		return strings.TrimSpace(strings.TrimPrefix(token, "Bearer ")), "bearer"
	}
	return strings.TrimSpace(env["ANTHROPIC_API_KEY"]), "api_key"
}

// existingFor is the stored provider an import lands in: the same base URL and key, and for one alias's own
// provider (alias not ""), made from that alias on any computer (its source).
func existingFor(known []KnownProvider, base, key, alias string) string {
	for _, k := range known {
		if k.baseURL != base || k.key != key {
			continue
		}
		if alias == "" || strings.HasPrefix(k.source, "zshrc:"+alias+"@") {
			return k.name
		}
	}
	return ""
}

// MatchImportGroups sets where groups and their variants land (existingFor): a variant by its alias too.
func MatchImportGroups(groups []ImportGroup, known []KnownProvider) {
	for i := range groups {
		g := &groups[i]
		g.Existing = existingFor(known, g.BaseURL, g.key, "")
		for j := range g.variants {
			v := &g.variants[j]
			v.Existing = existingFor(known, v.BaseURL, v.key, v.Aliases[0])
		}
	}
}

// importSettings are the settings the aliases of a group may set differently, the model aside, in the Preview's
// order (Differs): a merged group keeps the first alias's.
var importSettings = []struct {
	name string
	same func(a, b ImportGroup) bool
}{
	{"tiers", func(a, b ImportGroup) bool {
		return a.OpusModel == b.OpusModel && a.SonnetModel == b.SonnetModel && a.HaikuModel == b.HaikuModel &&
			a.FableModel == b.FableModel && a.SmallModel == b.SmallModel && a.SubagentModel == b.SubagentModel &&
			a.SubagentForce == b.SubagentForce
	}},
	{"effort", func(a, b ImportGroup) bool { return a.Effort == b.Effort }},
	{"args", func(a, b ImportGroup) bool { return slices.Equal(a.Args, b.Args) }},
	{"limits", func(a, b ImportGroup) bool {
		return a.CompactWindow == b.CompactWindow && a.MaxContext == b.MaxContext && a.TimeoutMS == b.TimeoutMS
	}},
	{"proxy", func(a, b ImportGroup) bool { return a.Proxy == b.Proxy && a.NoProxy == b.NoProxy }},
	{"headers", func(a, b ImportGroup) bool { return a.headers == b.headers }},
	{"env", func(a, b ImportGroup) bool { return a.env == b.env }},
	{"auth", func(a, b ImportGroup) bool { return a.Auth == b.Auth }},
	{"custom_model", func(a, b ImportGroup) bool {
		return a.CustomModel == b.CustomModel && a.CustomModelName == b.CustomModelName &&
			a.CustomModelDescription == b.CustomModelDescription
	}},
}

// importDiffers is what the aliases (each as its own provider) set differently, the model aside.
func importDiffers(variants []ImportGroup) []string {
	var out []string
	for _, setting := range importSettings {
		if slices.ContainsFunc(variants[1:], func(v ImportGroup) bool { return !setting.same(variants[0], v) }) {
			out = append(out, setting.name)
		}
	}
	return out
}

// addImportedModel adds m to models, or raises a known one's context window; reports whether models changed.
func addImportedModel(models *[]proto.ProviderModel, m proto.ProviderModel) bool {
	for i := range *models {
		if (*models)[i].ID == m.ID {
			if m.ContextWindow <= (*models)[i].ContextWindow {
				return false
			}
			(*models)[i].ContextWindow = m.ContextWindow
			return true
		}
	}
	*models = append(*models, m)
	return true
}

// MergeImportedModels puts the imported models into an existing provider's: new ids added, the rest untouched
// except an unknown context window. Reports whether anything changed.
func MergeImportedModels(dst *[]proto.ProviderModel, from []proto.ProviderModel) bool {
	changed := false
	for _, m := range from {
		changed = addImportedModel(dst, m) || changed
	}
	return changed
}

// KnownProviders opens only the keys needed to match aliases against every stored provider.
// A key failure cannot be treated as an absent provider; unrelated sealed headers and environment stay opaque.
// A key that is a reference stays the reference (launcher_secrets.go): it matches no alias's key and is not resolved.
func KnownProviders(stored []StoredLauncher, open func(string) (string, error)) ([]KnownProvider, error) {
	known := make([]KnownProvider, 0, len(stored))
	for _, l := range stored {
		key, err := open(l.KeySealed)
		if err != nil {
			return nil, i18n.Err("assistant-models.err_key_decrypt")
		}
		// One stored before saving dropped a trailing /v1 is the same gateway.
		known = append(known, KnownProvider{name: l.Name, baseURL: l.LaunchBaseURL(), key: key, source: l.Source})
	}
	return known, nil
}

// ImportedLauncher is g as a new stored launcher, its secrets not yet sealed: every computer, on demand, and taken on
// a computer with a service of its own (the alias there makes it count as having one).
func ImportedLauncher(g ImportGroup, now time.Time) StoredLauncher {
	l := StoredLauncher{ManagedLauncher: g.ManagedLauncher, Created: now, Updated: now}
	l.HasHeaders, l.HasEnv = false, false // the Preview's; a stored launcher's come from its sealed ones
	use := proto.OwnServiceUse
	_ = ScopeInput{OwnService: &use}.ApplyScope(&l, true, false) // docs/integrations/launchers.md "Device scope and on-demand delivery"
	if l.Auth == "api_key" {
		l.Auth = "" // stored as the default
	}
	l.APIKey, l.Headers, l.Env = "", "", "" // only ever stored sealed
	return l
}

// sealImported makes g a stored launcher: the key, headers and env sealed.
func sealImported(g ImportGroup, now time.Time, seal func(string) (string, error)) (StoredLauncher, error) {
	l := ImportedLauncher(g, now)
	for _, secret := range []struct {
		value string
		to    *string
	}{{g.key, &l.KeySealed}, {g.headers, &l.HeadersSealed}, {g.env, &l.EnvSealed}} {
		if secret.value == "" {
			continue
		}
		sealed, err := seal(secret.value)
		if err != nil {
			return l, err
		}
		*secret.to = sealed
	}
	return l, nil
}

// ClaimImportName is the name a new provider called name is saved under: the first of name, name-2, name-3… not
// taken, which is taken from then on.
func ClaimImportName(taken map[string]bool, name string) string {
	out := name
	for n := 2; taken[out]; n++ {
		out = fmt.Sprintf("%s-%d", name, n)
	}
	taken[out] = true
	return out
}

// AssignImportNames names what an import of groups would create (CreateAs, when it is not Name), the one rule of the Preview
// and the import: groups in the Preview's order, against taken (importTaken); a group and its variants each against
// what earlier groups may take (the user picks merged or split later), and every name a group may take is taken for
// the groups after it. What lands in an existing provider is named nothing.
func AssignImportNames(groups []ImportGroup, taken map[string]bool) {
	name := func(taken map[string]bool, g *ImportGroup) {
		g.CreateAs = ""
		if g.Existing == "" {
			if n := ClaimImportName(taken, g.Name); n != g.Name {
				g.CreateAs = n
			}
		}
	}
	for i := range groups {
		g := &groups[i]
		merged, split := maps.Clone(taken), maps.Clone(taken)
		name(merged, g)
		for j := range g.variants {
			name(split, &g.variants[j])
		}
		maps.Copy(taken, merged)
		maps.Copy(taken, split)
	}
}

// ImportTarget is the provider g lands in: the stored one it merges into, else the one it makes.
func ImportTarget(g ImportGroup, stored []StoredLauncher) StoredLauncher {
	if i := slices.IndexFunc(stored, func(l StoredLauncher) bool { return l.Name == g.Existing }); g.Existing != "" && i >= 0 {
		return stored[i]
	}
	return ImportedLauncher(g, time.Time{})
}

// withImportSources fills the hide check of g's aliases and its variants' (aliasHide), against what they land in.
// ImportPicks are the groups in.Providers names, in that order and each once, a group in.Split names as its variants
// (one provider per alias); a name that is no group, or a split one that is not picked, is an error.
func ImportPicks(groups []ImportGroup, in ImportRequest) ([]ImportGroup, error) {
	for _, name := range in.Split {
		if !slices.Contains(in.Providers, name) {
			return nil, i18n.Err("assistant-models_import.err_nothing_named", i18n.Args{"name": name})
		}
	}
	var out []ImportGroup
	for k, name := range in.Providers {
		i := slices.IndexFunc(groups, func(g ImportGroup) bool { return g.Name == name })
		if i < 0 {
			return nil, i18n.Err("assistant-models_import.err_nothing_named", i18n.Args{"name": name})
		}
		if slices.Contains(in.Providers[:k], name) {
			continue // named twice: imported once
		}
		if slices.Contains(in.Split, name) && len(groups[i].variants) > 0 {
			out = append(out, groups[i].variants...)
		} else {
			out = append(out, groups[i])
		}
	}
	return out, nil
}

// ImportRequest is POST /api/v1/launchers/import's body: the groups to import (by name), the ones of them to import
// as one provider per alias, and whether to hide the aliases where that is safe. A body without split or
// hide_aliases (an older app) merges every group and hides nothing. Alias reads only that alias of the machine.
type ImportRequest struct {
	Machine     string   `json:"machine"`
	Alias       string   `json:"alias"`
	Providers   []string `json:"providers"`
	Split       []string `json:"split"`
	HideAliases bool     `json:"hide_aliases"`
}

// ImportResult is what an import did: the providers created and updated, the aliases hidden, and the ones that
// stay with why (hide in_use or elsewhere).
type ImportResult struct {
	Created []string       `json:"created"`
	Updated []string       `json:"updated"`
	Hidden  []string       `json:"hidden"`
	Kept    []ImportSource `json:"kept"`
}

// ImportSource is one alias of an imported provider: its file and whether hiding it is safe (uses: what uses it,
// elsewhere: the computers where the provider would not stand in for it).
type ImportSource struct {
	Alias     string   `json:"alias"`
	File      string   `json:"file,omitempty"`
	Hide      string   `json:"hide"`
	Uses      []string `json:"uses,omitempty"`
	Elsewhere []string `json:"elsewhere,omitempty"`
}

// Alternatives returns the individual aliases of a merged group.
func (g ImportGroup) Alternatives() []ImportGroup { return g.variants }

func (g ImportGroup) Key() string { return g.key }

// ImportLanding links a picked alias to the provider that will replace it.
type ImportLanding struct{ Alias, Provider, Key string }

// PrepareImport resolves the picked groups against the checked snapshot and prepares their sealed records.
func (d *Domain) PrepareImport(groups []ImportGroup, in ImportRequest, list []StoredLauncher, known []KnownProvider, taken map[string]bool, res *ImportResult, seal func(string) (string, error)) ([]StoredLauncher, []ImportLanding, error) {
	// The Preview may precede another mutation: where each lands and the names it takes are worked out again against
	// today's checked snapshot, by the Preview's rules.
	MatchImportGroups(groups, known)
	AssignImportNames(groups, taken)
	now := d.now().UTC()
	var landed []ImportLanding
	picks, _ := ImportPicks(groups, in) // the names were checked above; the groups now as MatchImportGroups and AssignImportNames left them
	for _, g := range picks {
		target := g.Existing
		if target != "" {
			j := slices.IndexFunc(list, func(l StoredLauncher) bool { return l.Name == g.Existing })
			if j >= 0 && MergeImportedModels(&list[j].Models, g.Models) {
				list[j].Updated = now
			}
			if !slices.Contains(res.Updated, target) {
				res.Updated = append(res.Updated, target)
			}
		} else {
			g.Name = cmp.Or(g.CreateAs, g.Name)
			l, err := sealImported(g, now, seal)
			if err != nil {
				return nil, nil, err
			}
			list = append(list, l)
			res.Created = append(res.Created, l.Name)
			target = l.Name
		}
		for _, a := range g.Aliases {
			landed = append(landed, ImportLanding{a, target, g.key})
		}
	}
	return list, landed, nil
}
