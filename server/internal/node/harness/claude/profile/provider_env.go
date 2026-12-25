package profile

import (
	"cmp"
	_ "embed"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/modelhttp"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/shellcmd"
)

//go:embed refusal_fallback_models.txt
var refusalFallbackModels string

const ArtifactsOff = "CLAUDE_CODE_DISABLE_ARTIFACT=1"
const ToolSearchEnv = "ENABLE_TOOL_SEARCH"

// ProviderPolicy applies the native Claude launcher configuration to a fresh process.
type ProviderPolicy struct {
	Capacity func(proto.ManagedLauncher, string) int
}

// LegacyEnvClear: what `personad launch` has always dropped from the shell (another launcher or account) before a
// managed launcher from before #2455 runs. A trailing "*" is a prefix.
var LegacyEnvClear = []string{"ANTHROPIC_*", "CLAUDE_CODE_USE_BEDROCK*", "CLAUDE_CODE_USE_VERTEX*",
	"CLAUDE_CODE_USE_FOUNDRY*", "CLAUDE_CODE_OAUTH_TOKEN*", "CLAUDE_CODE_SUBAGENT_MODEL*"}

// ProviderEnvClear: what claude must not inherit before a provider's own env is set: LegacyEnvClear and every other
// variable providerEnv may set but the proxy: the shell's stays (a gateway reachable only through it) unless the
// provider has its own (ProxyEnvClear).
var ProviderEnvClear = append(slices.Clone(LegacyEnvClear), "CLAUDE_CODE_EFFORT_LEVEL", "CLAUDE_CODE_MAX_CONTEXT_TOKENS",
	"CLAUDE_CODE_AUTO_COMPACT_WINDOW", "API_TIMEOUT_MS")

// ProxyEnvClear: the shell's proxy, dropped when the provider sets its own.
var ProxyEnvClear = []string{"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "no_proxy", "ALL_PROXY", "all_proxy"}

// envClearFor is what to drop before l runs: a launcher from before #2455 keeps the shell's proxy and timeout, as it
// always has; a provider keeps the shell's proxy unless it has one. Its bypass list replaces the shell's in both
// spellings, with inherited entries merged by `personad launch` when it follows the shell's proxy (MergesNoProxy).
// What the launcher's own environment sets (Env) goes too, a proxy variable in both spellings: its value is the one
// that counts. So does the reply limit when the provider's models set one.
func (p ProviderPolicy) ClearEnvironment(l proto.ManagedLauncher) []string {
	var clear []string
	switch {
	case !HasProviderOverrides(l):
		clear = slices.Clone(LegacyEnvClear)
	case l.Proxy != "":
		clear = append(slices.Clone(ProviderEnvClear), ProxyEnvClear...)
	case l.NoProxy != "":
		clear = append(slices.Clone(ProviderEnvClear), "NO_PROXY", "no_proxy")
	default:
		clear = slices.Clone(ProviderEnvClear)
	}
	// The reply limit only when Persona works one out (OutputTokens): otherwise the shell's stays, as it always has. One
	// the launcher's own environment sets is cleared below with the rest of it, in its order.
	if p.OutputLimits(l) != nil {
		_, set := p.Environment(l, "", "", false)[MaxOutputEnv]
		clear = withOutputClear(clear, set)
	}
	for _, kv := range shellcmd.EnvAssignments(l.Env) {
		for _, k := range append([]string{kv[0]}, shellcmd.ProxySpellings(kv[0])...) {
			if !slices.Contains(clear, k) {
				clear = append(clear, k)
			}
		}
	}
	return clear
}

// MergesNoProxy says whether l's bypass list is added to the ones its claude would otherwise read (#6238): the user's
// settings env's, else the shell's at launch or the node's for the main conversation (WithInheritedNoProxy). Only for a
// provider that follows the
// computer's proxy, whose list goes with it. One with a proxy of its own brings its whole list: the computer's is for
// the computer's proxy, and its "*" or the gateway in it would turn the provider's off. Nor when the provider's own
// environment sets the list or a proxy (it is set after everything else), or the list is "*" (no proxy at all).
func MergesNoProxy(l proto.ManagedLauncher) bool {
	if l.Proxy != "" || l.NoProxy == "" || l.NoProxy == "*" {
		return false
	}
	return !slices.ContainsFunc(shellcmd.EnvAssignments(l.Env), func(kv [2]string) bool {
		return slices.Contains([]string{"NO_PROXY", "HTTP_PROXY", "HTTPS_PROXY"}, strings.ToUpper(kv[0]))
	})
}

// WithInheritedNoProxy is env (KEY=value entries) with the bypass lists lookup gives added to the provider's
// (addNoProxy), for a launcher that MergesNoProxy: the provider's hosts go direct, and the inherited ones keep going
// direct for the commands Claude runs (#6238).
func WithInheritedNoProxy(env []string, lookup func(string) string) []string {
	upper, lower := addNoProxy(shellcmd.EnvValue(env, "NO_PROXY"), lookup)
	out := slices.Clone(env)
	for i, kv := range out {
		switch k, _, _ := strings.Cut(kv, "="); k {
		case "NO_PROXY":
			out[i] = k + "=" + upper
		case "no_proxy":
			out[i] = k + "=" + lower
		}
	}
	return out
}

// addNoProxy is ours (a provider's bypass list) added to each spelling's list that lookup gives, else to the other
// spelling's, so a tool that reads one spelling first keeps the hosts it had (Go NO_PROXY, curl and the runtime under
// Claude Code no_proxy): NO_PROXY's, then no_proxy's.
func addNoProxy(ours string, lookup func(string) string) (upper, lower string) {
	u, l := lookup("NO_PROXY"), lookup("no_proxy")
	return shellcmd.MergeNoProxy(ours, cmp.Or(u, l)), shellcmd.MergeNoProxy(ours, cmp.Or(l, u))
}

const (
	// OneMillionSuffix: Claude Code runs a model with a 1M context window only when its name says so.
	OneMillionSuffix = "[1m]"
	// StandardWindow: the window Claude Code assumes for a model, and the main conversation's compact window.
	StandardWindow = 200000
	// MarkedWindow: the window Claude Code counts for a model whose name ends in [1m].
	MarkedWindow = 1000000
	// GatewayTimeoutMS: API_TIMEOUT_MS for a gateway that sets none (slow third-party gateways, cindy's default).
	GatewayTimeoutMS = 3000000
	// UnknownModelOutput: the longest reply Claude Code asks a model it does not know for, and UnknownModelOutputCap
	// the most CLAUDE_CODE_MAX_OUTPUT_TOKENS raises that to (2.1.325, and the official env-vars reference).
	UnknownModelOutput    = 32000
	UnknownModelOutputCap = 128000
)

// MaxOutputEnv: the longest reply Claude Code asks for, one value for every model of the process, each capped at its
// own limit (OutputTokens). OutputMarkEnv carries the same value wherever Persona works one out: Claude Code passes
// its environment to the commands it runs, so a `personad launch` inside such a session can tell the value it
// inherited from Persona (still equal to the mark) from one the user set (InheritedOutputClear, #8816).
const (
	MaxOutputEnv  = "CLAUDE_CODE_MAX_OUTPUT_TOKENS"
	OutputMarkEnv = "PERSONA_MAX_OUTPUT_TOKENS"
)

// outputWindowShare: a model's reply is asked for at most this share of its window (1/8, outputLimit, #8816). A gateway
// that counts input plus max_tokens against the window refuses a request once the input passes the window less that
// reply; Claude Code reserves only min(max output, 20000) below the window before it compacts, so a larger reply opens
// a stretch where such a gateway refuses every turn. Claude Code retries with less when the refusal is worded like
// Anthropic's, not when the gateway words it as an OpenAI-compatible upstream does (2.1.325); then it fails the turn
// or compacts early. An eighth keeps that stretch in the last eighth of the window.
const outputWindowShare = 8

// processModelVars: the variables naming a model the process runs or can switch to (the session, a tier, the small
// model, sub-Agents, the /model menu's extra entry).
var processModelVars = []string{"ANTHROPIC_MODEL", "ANTHROPIC_DEFAULT_OPUS_MODEL", "ANTHROPIC_DEFAULT_SONNET_MODEL",
	"ANTHROPIC_DEFAULT_FABLE_MODEL", "ANTHROPIC_DEFAULT_HAIKU_MODEL", "ANTHROPIC_SMALL_FAST_MODEL",
	"CLAUDE_CODE_SUBAGENT_MODEL", "ANTHROPIC_CUSTOM_MODEL_OPTION"}

// claudeTierAliases: names Claude Code resolves to one of its tiers (whose model processModelVars already name), and
// tierAliasVars the variable each tier alias passed as --model runs.
var claudeTierAliases = []string{"opus", "sonnet", "haiku", "fable", "best", "opusplan", "default", "inherit"}

var tierAliasVars = map[string]string{"opus": "ANTHROPIC_DEFAULT_OPUS_MODEL", "sonnet": "ANTHROPIC_DEFAULT_SONNET_MODEL",
	"haiku": "ANTHROPIC_DEFAULT_HAIKU_MODEL", "fable": "ANTHROPIC_DEFAULT_FABLE_MODEL",
	"best": "ANTHROPIC_DEFAULT_OPUS_MODEL"} // best runs what opus does (Claude Code 2.1.321)

// KnowsModel: m looks like one of Claude's own IDs, also inside a gateway's spelling of it (anthropic/claude-opus-5-5,
// a dated ID, claude-3-5-sonnet): Claude Code matches its known IDs anywhere in a name and asks such a model for its
// own output limit. A family name with a version is needed: a gateway's …-claude-distill or claude-opus-distill-…,
// and claude-sonnet-latest, are IDs Claude Code does not know.
func KnowsModel(m string) bool { return claudeIDRe.MatchString(m) }

var claudeIDRe = lazyre.New(`(?i)claude-(?:(?:opus|sonnet|haiku|fable|mythos|instant)-[0-9]|[0-9])`)

// IsTierAlias: m is a name Claude Code resolves to a model of its own (claudeTierAliases), "[1m]" or not.
func IsTierAlias(m string) bool {
	return slices.Contains(claudeTierAliases, strings.ToLower(strings.TrimSuffix(m, OneMillionSuffix)))
}

// ResolveTier is m with a tier alias (opus, sonnet, haiku, fable) replaced by the model its tier variable names (get),
// when that is no alias itself; otherwise m. An alias asked for with [1m] keeps it (withMarker), as Claude Code
// resolves one.
func ResolveTier(m string, get func(string) string) string {
	if k, ok := tierAliasVars[strings.ToLower(strings.TrimSuffix(m, OneMillionSuffix))]; ok {
		if v := get(k); v != "" && !IsTierAlias(v) {
			return withMarker(m, v)
		}
	}
	return m
}

// withMarker is model, the one a tier alias asked for (alias) stands for, with alias's [1m] when it has none: Claude
// Code runs `opus[1m]` as its Opus tier's model with the 1M window, whatever window that model is declared with, and
// a mapped --model without it would run in 200K (#10365).
func withMarker(alias, model string) string {
	if strings.HasSuffix(alias, OneMillionSuffix) && model != "" && !strings.HasSuffix(model, OneMillionSuffix) {
		return model + OneMillionSuffix
	}
	return model
}

// ManagedBaseURL is the Base URL claude runs provider l against: the one its own environment sets, else the stored one
// (LaunchBaseURL); "" is Anthropic's own API.
func ManagedBaseURL(l proto.ManagedLauncher) string {
	base := l.LaunchBaseURL()
	for _, kv := range shellcmd.EnvAssignments(l.Env) {
		if kv[0] == "ANTHROPIC_BASE_URL" {
			base = kv[1]
		}
	}
	return base
}

// AnthropicEndpoint: base, an ANTHROPIC_BASE_URL ("" none), is Anthropic's own API, as Claude Code tells it (the host
// api.anthropic.com, proto.AnthropicAPI). Anything else is a gateway, a relay or another vendor.
func AnthropicEndpoint(base string) bool {
	return strings.TrimSpace(base) == "" || proto.AnthropicAPI(base)
}

// tierAliasFields are the provider's own field for each tier alias (#10365): opus, best and opusplan run the Opus
// tier, haiku the Haiku one (else the small model, as providerEnv's Haiku tier), default and inherit none.
func tierAliasFields(l proto.ManagedLauncher, alias string) []string {
	switch strings.ToLower(strings.TrimSuffix(alias, OneMillionSuffix)) {
	case "opus", "best", "opusplan":
		return []string{l.OpusModel}
	case "sonnet":
		return []string{l.SonnetModel}
	case "haiku":
		return []string{l.HaikuModel, l.SmallModel}
	case "fable":
		return []string{l.FableModel}
	}
	return nil
}

// providerAliasModel is m for provider l behind a gateway (#10365): a model ID as it is; a tier alias (opus, sonnet…),
// which Claude Code would send to the gateway as the model's name once its tier variable holds no ID, is the
// provider's model for that tier, else its default model, else "" (none: the variables stay unset), with the alias's
// [1m] (withMarker). A field that holds an alias itself counts as empty; default and inherit are the provider's default
// model.
func providerAliasModel(l proto.ManagedLauncher, m string) string {
	if !IsTierAlias(m) {
		return m
	}
	for _, f := range append(tierAliasFields(l, m), l.Model) {
		if f != "" && !IsTierAlias(f) {
			return withMarker(m, f)
		}
	}
	return ""
}

// tierModelVars are the variables Claude Code sends as a model's name without resolving them again (a tier's
// model), then those it resolves a tier alias in through them: the order withoutTierAliases mends them in.
var tierModelVars = []string{"ANTHROPIC_DEFAULT_OPUS_MODEL", "ANTHROPIC_DEFAULT_SONNET_MODEL", "ANTHROPIC_DEFAULT_FABLE_MODEL",
	"ANTHROPIC_DEFAULT_HAIKU_MODEL", "ANTHROPIC_MODEL", "ANTHROPIC_SMALL_FAST_MODEL", "CLAUDE_CODE_SUBAGENT_MODEL"}

// withoutTierAliases mends env, a gateway provider's, where its own environment named a model variable by a tier
// alias (#10365): the alias's model through the tier variables, else what providerEnv worked out (ours), else unset.
// Claude Code 2.1.291 sends a tier variable's value as the model's name (ANTHROPIC_DEFAULT_OPUS_MODEL=opus asks the
// gateway for "opus", which answers 404).
func withoutTierAliases(env, ours map[string]string) {
	for _, k := range tierModelVars {
		v, ok := env[k]
		if !ok || !IsTierAlias(v) {
			continue
		}
		switch r := ResolveTier(v, func(t string) string { return env[t] }); {
		case !IsTierAlias(r):
			env[k] = r
		case ours[k] != "" && !IsTierAlias(ours[k]):
			env[k] = ours[k]
		default:
			delete(env, k)
		}
	}
}

// providerModelArg is the --model a claude start of provider l passes for model (#10365): model as it is, but behind a
// gateway a tier alias is the model the provider's environment gives that tier (ResolveTier; opusplan the Opus tier's,
// as providerEnv reads it), or "" (no --model: the provider's default) when it gives none, default and inherit
// included. Anthropic's own API keeps the alias: Claude Code resolves it to a model that API serves.
func (p ProviderPolicy) ModelArg(l proto.ManagedLauncher, model string) string {
	if !IsTierAlias(model) || l.AgentType() != "claude" || AnthropicEndpoint(ManagedBaseURL(l)) {
		return model
	}
	env := p.Environment(l, "", "", false)
	if r := ResolveTier(PlanTier(model), func(k string) string { return env[k] }); !IsTierAlias(r) {
		return r
	}
	return ""
}

// planTier is m with opusplan (Opus in plan mode, Sonnet otherwise) read as the Opus tier, [1m] kept: a gateway
// provider's process runs one model for it (providerAliasModel).
func PlanTier(m string) string {
	if strings.EqualFold(strings.TrimSuffix(m, OneMillionSuffix), "opusplan") {
		return withMarker(m, "opus")
	}
	return m
}

// OutputTokens is CLAUDE_CODE_MAX_OUTPUT_TOKENS for a process with env's models (#8798), limit giving what a model
// may be asked for (outputLimit, 0 none), and 0 to leave Claude Code's own limit: the least of the models the process
// runs, capped at what Claude Code accepts, when that raises the 32000 it asks a model it does not know for. None when
// the session's model is a Claude one, a tier alias that resolves to no model of the gateway's included (its own limit
// is its full one, and a lower value would lower it), and none when a model that is not reports no limit: the one
// value serves them all, and asking a model for more than it writes is refused by a strict gateway. A Claude-looking
// model with no limit is left to Claude Code, which holds a model it knows to that model's own limit.
func OutputTokens(limit func(string) int, env map[string]string) int {
	session := ResolveTier(env["ANTHROPIC_MODEL"], func(k string) string { return env[k] })
	if session == "" || IsTierAlias(session) || KnowsModel(session) {
		return 0
	}
	n := 0
	for _, k := range processModelVars {
		m := env[k]
		if k == "ANTHROPIC_MODEL" {
			m = session
		}
		if m == "" || IsTierAlias(m) { // a tier's own variable names its model
			continue
		}
		switch got := limit(m); {
		case got > 0:
			if n == 0 || got < n {
				n = got
			}
		case !KnowsModel(m):
			return 0
		}
	}
	if n <= UnknownModelOutput {
		return 0
	}
	return min(n, UnknownModelOutputCap)
}

// outputLimit is what OutputTokens counts for l's model m ("<id>" or "<id>[1m]"): ModelOutputLimit by the window l
// declares for its process (declaredCapacity).
func (p ProviderPolicy) OutputLimit(l proto.ManagedLauncher, m string) int {
	pm, _ := ProviderModel(l, m)
	return ModelOutputLimit(pm, p.declaredCapacity(l))
}

// ModelOutputLimit is pm's reported max_output_tokens, at most an eighth of its window (its context_window, or declared
// when that is smaller, as providerCapacity reads them; outputWindowShare); 0 when either is unknown.
func ModelOutputLimit(pm proto.ProviderModel, declared int) int {
	if w := harness.SmallerCapacity(pm.ContextWindow, declared); pm.MaxOutputTokens > 0 && w > 0 {
		return min(pm.MaxOutputTokens, w/outputWindowShare)
	}
	return 0
}

// declaredCapacity is the window l declares for every model of its process, 0 none: providerCapacity without a model.
func (p ProviderPolicy) declaredCapacity(l proto.ManagedLauncher) int {
	return p.Capacity(proto.ManagedLauncher{MaxContext: l.MaxContext, Env: l.Env, Args: l.Args}, "")
}

// OutputLimits are outputLimit of l's models by ID, for `personad launch` to work out the reply limit for the model the
// session runs (launcher.env's max_output_tokens, SessionOutput); nil when none has one, or l's own environment sets
// the variable (its value stands).
func (p ProviderPolicy) OutputLimits(l proto.ManagedLauncher) map[string]int {
	if slices.ContainsFunc(shellcmd.EnvAssignments(l.Env), func(kv [2]string) bool { return kv[0] == MaxOutputEnv }) {
		return nil
	}
	var out map[string]int
	declared := p.declaredCapacity(l)
	for _, pm := range l.Models {
		if n := ModelOutputLimit(pm, declared); n > 0 {
			if out == nil {
				out = map[string]int{}
			}
			out[pm.ID] = n
		}
	}
	return out
}

// withOutputClear is clear dropping the shell's reply limit and its mark exactly when the launch sets them (set):
// otherwise the shell's stay (InheritedOutputClear says which go).
func withOutputClear(clear []string, set bool) []string {
	clear = slices.DeleteFunc(slices.Clone(clear), func(k string) bool { return k == MaxOutputEnv || k == OutputMarkEnv })
	if set {
		clear = append(clear, MaxOutputEnv, OutputMarkEnv)
	}
	return clear
}

// InheritedOutputClear is clear for a launch whose environment (lookup) may come from a session Persona launched with
// a reply limit (#8816): when env sets none, the inherited value goes if it is still the one Persona marked, and the
// mark goes either way; a value the user set (no mark, or another value) stays.
func InheritedOutputClear(clear, env []string, lookup func(string) string) []string {
	mark := lookup(OutputMarkEnv)
	if mark == "" {
		return clear
	}
	gone := []string{OutputMarkEnv}
	if !slices.Contains(shellcmd.EnvNames(env), MaxOutputEnv) && lookup(MaxOutputEnv) == mark {
		gone = append(gone, MaxOutputEnv)
	}
	clear = slices.Clone(clear)
	for _, k := range gone {
		if !slices.Contains(clear, k) {
			clear = append(clear, k)
		}
	}
	return clear
}

// UnpinnedOutput is a settings "env" without the reply limit Persona worked out (the mark says so): the process env
// carries it for the model the session runs, and a value in the user's own settings env wins over it. One the
// provider's own environment sets stays pinned like the rest of it.
func UnpinnedOutput(env map[string]string) map[string]string {
	if _, worked := env[OutputMarkEnv]; worked {
		env = maps.Clone(env)
		delete(env, MaxOutputEnv)
		delete(env, OutputMarkEnv)
	}
	return env
}

// SessionModel is the model a claude `personad launch` starts runs: the last --model of the caller's arguments, else
// of the launcher's own, else the environment's ANTHROPIC_MODEL (the provider's, its own env included); a tier alias
// (--model opus) is that tier's model (ResolveTier).
func SessionModel(args, launcherArgs, env []string) string {
	m := cmp.Or(shellcmd.LastModelArg(args), shellcmd.LastModelArg(launcherArgs), shellcmd.EnvValue(env, "ANTHROPIC_MODEL"))
	return ResolveTier(m, func(k string) string { return shellcmd.EnvValue(env, k) })
}

// SessionOutput is launcher.env's env and clear list with the reply limit for the model the session runs (session):
// the node works it out for the provider's model, and a start's --model may name another, which then runs beside the
// provider's tiers. limits nil (an older node, or the provider's own environment sets it): as they are.
func SessionOutput(env, clear []string, limits map[string]int, session string) ([]string, []string) {
	if limits == nil {
		return env, clear
	}
	m := map[string]string{}
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		m[k] = v
	}
	if session != "" {
		m["ANTHROPIC_MODEL"] = session
	}
	n := OutputTokens(func(x string) int { return cmp.Or(limits[x], limits[strings.TrimSuffix(x, OneMillionSuffix)]) }, m)
	env = shellcmd.WithoutEnv(env, []string{MaxOutputEnv, OutputMarkEnv})
	if n > 0 {
		v := strconv.Itoa(n)
		env = append(env, MaxOutputEnv+"="+v, OutputMarkEnv+"="+v)
	}
	return env, withOutputClear(clear, n > 0)
}

// ProviderModel is what l knows of model m ("<id>" or "<id>[1m]").
func ProviderModel(l proto.ManagedLauncher, m string) (proto.ProviderModel, bool) {
	id := strings.TrimSuffix(m, OneMillionSuffix)
	for _, pm := range l.Models {
		if pm.ID == m || pm.ID == id {
			return pm, true
		}
	}
	return proto.ProviderModel{}, false
}

// SDKModel is the name Claude Code runs m (pm what is known of it) as: with [1m] for a window over 200K.
func SDKModel(m string, pm proto.ProviderModel) string {
	if pm.ContextWindow > StandardWindow && !strings.HasSuffix(m, OneMillionSuffix) {
		return m + OneMillionSuffix
	}
	return m
}

// tierModel is the name Claude Code runs l's model m as when a tier, the small model or the subagent model names it
// (#5149): with [1m] when l's models give it a window of 1M or more (Claude Code drops the marker before it calls the
// gateway). A marked model counts as 1M whatever CLAUDE_CODE_MAX_CONTEXT_TOKENS says, and that and the compact window
// are one value per process, the session model's: a window over 200K but under 1M stays unmarked, as before, rather
// than be counted as 1M with nothing holding it to its size.
func tierModel(l proto.ManagedLauncher, m string) string {
	if pm, _ := ProviderModel(l, m); pm.ContextWindow >= MarkedWindow {
		return SDKModel(m, pm)
	}
	return m
}

// declaredModelID is a model ID as the fallback check compares it: trimmed, lower case and without a trailing context
// marker such as "[1m]" (Claude Code drops it before it calls the gateway).
func declaredModelID(id string) string {
	id = strings.ToLower(strings.TrimSpace(id))
	if i := strings.LastIndexByte(id, '['); i >= 0 && strings.HasSuffix(id, "]") {
		id = strings.TrimSpace(id[:i])
	}
	return id
}

// lacksRefusalFallback: l declares the models its gateway serves (Models, blank IDs aside) and at least one of
// refusalFallbackModels is not among them. A launcher that declares none is not known to lack any.
func (p ProviderPolicy) lacksRefusalFallback(l proto.ManagedLauncher) bool {
	declared := map[string]bool{}
	for _, m := range l.Models {
		if id := declaredModelID(m.ID); id != "" {
			declared[id] = true
		}
	}
	if len(declared) == 0 {
		return false
	}
	return slices.ContainsFunc(strings.Fields(refusalFallbackModels), func(m string) bool { return !declared[m] })
}

// HasProviderOverrides: a provider as #2455 models it (an API provider, or any of its fields set), which gets a gateway's
// extras (no nonessential traffic, a long timeout). A launcher from before gets exactly the env it always had.
func HasProviderOverrides(l proto.ManagedLauncher) bool {
	return l.Kind == "api" || len(l.Models) > 0 || l.OpusModel != "" || l.SonnetModel != "" || l.HaikuModel != "" ||
		l.FableModel != "" || l.SubagentForce || l.Headers != "" || l.HasHeaders || l.Proxy != "" || l.NoProxy != "" ||
		l.Env != "" || l.HasEnv ||
		l.TimeoutMS != 0 || l.CompactWindow != 0 || l.MaxContext != 0 || l.Effort != "" || l.Source != ""
}

// providerEnv is the environment claude runs provider l with, for this model and effort ("" for the provider's own),
// for an assistant conversation (mainConversation: it switches its own thinking level) or not. A "" value means set empty: the variable must not come from anywhere else (the
// other credential of the two, which a gateway seeing both refuses with 401). What the shell carries is cleared
// first (providerEnvClear); settings env cannot unset, so a value here is the only way to override one there.
//
// Kept as it was for a launcher from before #2455 (managedEnvOrder): the gateway URL always (empty for none); no key
// stored (or the hub could not open it), neither credential, so Claude uses whatever sign-in it has; no model, none of
// the model variables. The Haiku tier is HaikuModel, else SmallModel (what it was), else the model. A tier, the small
// model or the subagent model named explicitly gets [1m] by its own window (tierModel).
func (p ProviderPolicy) Environment(l proto.ManagedLauncher, model, effort string, mainConversation bool) map[string]string {
	// The provider's own environment replaces the endpoint below: fallback policy belongs to that effective gateway,
	// not the stored one. An empty override means the official default, not a custom gateway with no models declared.
	gateway := !AnthropicEndpoint(ManagedBaseURL(l))
	// Claude Code adds /v1/messages: a provider stored with a trailing /v1, from a hub before it dropped it, would
	// otherwise call /v1/v1/messages though Test connection passed.
	env := map[string]string{"ANTHROPIC_BASE_URL": l.LaunchBaseURL()}
	if l.BaseURL != "" && HasProviderOverrides(l) {
		env["CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC"] = "1"
		env["API_TIMEOUT_MS"] = strconv.Itoa(cmp.Or(l.TimeoutMS, GatewayTimeoutMS))
		// Claude Code moves a refused reply to a fallback model of its own choosing (refusalFallbackModels), an ID no
		// setting changes, and a gateway that does not serve it answers 404 after two requests that cannot succeed
		// (#7319). Off when the launcher's model list shows the gateway lacks one: the turn then ends on its refusal,
		// which the assistant's recovery reads (assistant_recovery.go). A launcher that declares no list, or one with
		// them all, keeps Claude Code's fallback; the launcher's own environment, applied below, wins either way.
		if gateway && p.lacksRefusalFallback(l) {
			env["CLAUDE_CODE_DISABLE_REFUSAL_FALLBACK"] = "1"
		}
	} else if l.TimeoutMS > 0 {
		env["API_TIMEOUT_MS"] = strconv.Itoa(l.TimeoutMS)
	}
	switch {
	case l.APIKey == "":
	case l.BearerAuth():
		env["ANTHROPIC_AUTH_TOKEN"], env["ANTHROPIC_API_KEY"] = strings.TrimPrefix(l.APIKey, "Bearer "), ""
	default:
		env["ANTHROPIC_API_KEY"], env["ANTHROPIC_AUTH_TOKEN"] = l.APIKey, ""
	}
	set := func(k, v string) {
		if v != "" {
			env[k] = v
		}
	}
	m := cmp.Or(model, l.Model)
	if gateway {
		m = providerAliasModel(l, m) // a tier alias is the provider's own model for it, or none (#10365)
	}
	pm, _ := ProviderModel(l, m)
	run := SDKModel(m, pm)
	if l.CatalogOnly {
		run = m
	}
	// A tier, the small model or the subagent model set explicitly runs by its own window, else as the session's model.
	// Behind a gateway a tier alias in one of them counts as unset: Claude Code would send it as the model's name.
	tier := func(explicit ...string) string {
		for _, e := range explicit {
			if e != "" && !(gateway && IsTierAlias(e)) {
				return tierModel(l, e)
			}
		}
		return run
	}
	set("ANTHROPIC_MODEL", run)
	set("ANTHROPIC_DEFAULT_OPUS_MODEL", tier(l.OpusModel))
	set("ANTHROPIC_DEFAULT_SONNET_MODEL", tier(l.SonnetModel))
	set("ANTHROPIC_DEFAULT_FABLE_MODEL", tier(l.FableModel))
	set("ANTHROPIC_DEFAULT_HAIKU_MODEL", tier(l.HaikuModel, l.SmallModel))
	set("ANTHROPIC_SMALL_FAST_MODEL", tier(l.SmallModel))
	// Subagents follow the model unless the provider says otherwise (workflows, multi-agent runs).
	set("CLAUDE_CODE_SUBAGENT_MODEL", tier(l.SubagentModel))
	if l.SubagentForce {
		env["CLAUDE_CODE_SUBAGENT_MODEL_FORCE"] = "1"
	}
	w := pm.ContextWindow
	if l.MaxContext > 0 {
		env["CLAUDE_CODE_MAX_CONTEXT_TOKENS"] = strconv.Itoa(l.MaxContext)
	} else if w > StandardWindow {
		env["CLAUDE_CODE_MAX_CONTEXT_TOKENS"] = strconv.Itoa(w)
	}
	// The compact window the provider declares, else its model's window; none when neither is known, and Claude Code
	// compacts by the model it knows. The same for an assistant conversation as for an agent (#3066); an assistant start
	// writes its own, which holds the main conversation to assistant.main_compact_window (#7314, perStartEnv).
	if c := cmp.Or(l.CompactWindow, w); c > 0 {
		env["CLAUDE_CODE_AUTO_COMPACT_WINDOW"] = strconv.Itoa(c)
	}
	// Claude Code puts CLAUDE_CODE_EFFORT_LEVEL above --effort and /effort, which would override the caller's
	// choice and lock the session's effort control (#2307). A default effort goes to the command line (--effort)
	// instead, and the environment variable is set only when the provider's own env sets it explicitly.
	baseURL := l.LaunchBaseURL()
	for _, kv := range shellcmd.EnvAssignments(l.Env) {
		if kv[0] == "ANTHROPIC_BASE_URL" {
			baseURL = kv[1]
		}
	}
	headers := l.Headers
	if modelhttp.OpenCodeGo(baseURL) && !modelhttp.HasOpenCodeSessionHeader(headers) {
		line := modelhttp.OpenCodeSessionHeader + ": " + modelhttp.OpenCodeSessionID("launcher:"+cmp.Or(l.Name, baseURL))
		if strings.TrimSpace(headers) == "" {
			headers = line
		} else {
			headers = strings.TrimRight(headers, "\n") + "\n" + line
		}
	}
	set("ANTHROPIC_CUSTOM_HEADERS", headers)
	// Both spellings: Node's fetch reads the lower-case one first, so an upper-case value alone would lose to a lower-case
	// one in the user's settings env.
	if l.Proxy != "" {
		for _, k := range []string{"HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy"} {
			env[k] = l.Proxy
		}
	}
	// Both spellings: Claude Code's own check reads both, but the runtime under it (Bun) takes no_proxy || NO_PROXY,
	// so a lower-case list from the shell alone would still send the gateway through the proxy (#6238). A provider with
	// a proxy of its own brings its whole list, an empty one too: one from the shell or the user's settings would apply
	// to its proxy. "*" is no proxy at all.
	if l.NoProxy != "" || l.Proxy != "" {
		env["NO_PROXY"], env["no_proxy"] = l.NoProxy, l.NoProxy
	}
	if l.CustomModel != "" {
		env["ANTHROPIC_CUSTOM_MODEL_OPTION"] = l.CustomModel
		set("ANTHROPIC_CUSTOM_MODEL_OPTION_NAME", l.CustomModelName)
		set("ANTHROPIC_CUSTOM_MODEL_OPTION_DESCRIPTION", l.CustomModelDescription)
	}
	k, v, _ := strings.Cut(ArtifactsOff, "=")
	env[k] = v
	// Claude Code keeps tool search off behind a Base URL that is not Anthropic's API, but any ENABLE_TOOL_SEARCH
	// value lifts that rule, and the assistant's own processes carry one: deferred tools, tool_reference blocks and
	// the ToolSearch tool then reach a gateway that may not represent them (400, #10365). Off here, every tool loaded
	// up front; the provider's own environment, applied below, opts in with ENABLE_TOOL_SEARCH=true.
	var ours map[string]string // what Persona worked out, for a tier alias in the launcher's own environment
	if gateway {
		env[ToolSearchEnv] = "false"
		ours = maps.Clone(env)
	}
	// The launcher's own environment last: it wins over all of the above (#5953); an empty value sets the variable
	// empty. A proxy variable goes in both spellings unless both are given, or the shell's other spelling would still
	// count. Not for an assistant conversation the thinking level, which it switches while it runs.
	vars := shellcmd.EnvAssignments(l.Env)
	given := map[string]bool{}
	for _, kv := range vars {
		given[kv[0]] = true
	}
	for _, kv := range vars {
		if mainConversation && kv[0] == "CLAUDE_CODE_EFFORT_LEVEL" {
			continue
		}
		env[kv[0]] = kv[1]
		for _, o := range shellcmd.ProxySpellings(kv[0]) {
			if !given[o] {
				env[o] = kv[1]
			}
		}
	}
	if gateway {
		withoutTierAliases(env, ours)
	}
	// The reply limit by the models the process ends up with (the launcher's own environment may name one), unless
	// that environment sets it itself (empty: Claude Code's own limit).
	if n := OutputTokens(func(m string) int { return p.OutputLimit(l, m) }, env); n > 0 && !given[MaxOutputEnv] {
		env[MaxOutputEnv], env[OutputMarkEnv] = strconv.Itoa(n), strconv.Itoa(n)
	}
	return env
}

// managedEnvOrder: the order `personad launch` has always set a managed launcher's variables in; any other comes
// after them, sorted.
var managedEnvOrder = []string{
	"ANTHROPIC_BASE_URL", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_API_KEY", "ANTHROPIC_MODEL", "ANTHROPIC_DEFAULT_FABLE_MODEL",
	"ANTHROPIC_DEFAULT_OPUS_MODEL", "ANTHROPIC_DEFAULT_SONNET_MODEL", "CLAUDE_CODE_SUBAGENT_MODEL",
	"ANTHROPIC_CUSTOM_MODEL_OPTION", "ANTHROPIC_CUSTOM_MODEL_OPTION_NAME", "ANTHROPIC_CUSTOM_MODEL_OPTION_DESCRIPTION",
	"ANTHROPIC_DEFAULT_HAIKU_MODEL", "ANTHROPIC_SMALL_FAST_MODEL", "CLAUDE_CODE_DISABLE_ARTIFACT",
}

// EnvironmentList is env as KEY=value entries, managedEnvOrder first. The two credentials keep the order they always had: the
// one with the key first, the emptied one after it.
func EnvironmentList(env map[string]string) []string {
	order := slices.Clone(managedEnvOrder)
	if env["ANTHROPIC_AUTH_TOKEN"] == "" {
		order[1], order[2] = order[2], order[1]
	}
	rest := maps.Clone(env)
	var out []string
	for _, k := range order {
		if v, ok := rest[k]; ok {
			out = append(out, k+"="+v)
			delete(rest, k)
		}
	}
	for _, k := range slices.Sorted(maps.Keys(rest)) {
		out = append(out, k+"="+rest[k])
	}
	return out
}

// perStartEnv: what an assistant start decides (its compact window, the launcher's declared one as
// assistantCompactionPolicy reads it, capped for the main conversation; its thinking level, switched while it runs) and
// so never goes into settings env, which would win over the start's own environment.
var perStartEnv = []string{"CLAUDE_CODE_AUTO_COMPACT_WINDOW", "CLAUDE_CODE_EFFORT_LEVEL"}

// PinnedEnv is env without perStartEnv: the part pinned over the user's ~/.claude/settings.json (the gateway, its key,
// the models), as a settings "env".
func PinnedEnv(env map[string]string) map[string]string {
	out := maps.Clone(env)
	for _, k := range perStartEnv {
		delete(out, k)
	}
	return out
}

// LaunchEnvironment is what `personad launch` drops from the shell and sets for a launcher (the node's clear and env lists):
// in the assistant's process (PERSONA_ASSISTANT=1), neither touches perStartEnv or CLAUDE_CONFIG_DIR, so its own
// compact window, thinking level and recorded profile stay. Terminal Agents retain the provider's full environment.
func LaunchEnvironment(clear, env []string, assistant bool) ([]string, []string) {
	if !assistant {
		return clear, env
	}
	clear = slices.DeleteFunc(slices.Clone(clear), func(c string) bool { return slices.Contains(perStartEnv, c) })
	env = slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		k, _, _ := strings.Cut(kv, "=")
		return slices.Contains(perStartEnv, k) || k == "CLAUDE_CONFIG_DIR"
	})
	clear = slices.DeleteFunc(clear, func(k string) bool { return k == "CLAUDE_CONFIG_DIR" })
	return clear, env
}

// DefaultEffort returns the provider's default effort level (its configured Effort,
// or its default model's DefaultEffort).
func DefaultEffort(l proto.ManagedLauncher) string {
	pm, _ := ProviderModel(l, l.Model)
	return cmp.Or(l.Effort, pm.DefaultEffort)
}

// NoEffortModels are the IDs of l's models its gateway says take no thinking level (ProviderModel.NoEffort), for
// `personad launch` to leave out the default level for one (launcher.env's no_effort, LaunchEffort).
func NoEffortModels(l proto.ManagedLauncher) []string {
	var ids []string
	for _, pm := range l.Models {
		if pm.NoEffort {
			ids = append(ids, pm.ID)
		}
	}
	return ids
}

// LaunchEffort is the default level `personad launch` passes as --effort (launcher.env's effort), "" when the
// session's model (SessionModel) is one of noEffort ("<id>" or "<id>[1m]", #8798): the provider's level is not asked
// of a model the gateway says has none. Leaving the flag out does not make Claude Code send no level: to a model it
// does not know it still sends its own default (high, 2.1.325). The start decides it once; a /model switch later in
// the session keeps the level it has.
func LaunchEffort(effort string, noEffort []string, session string) string {
	if effort == "" || session == "" {
		return effort
	}
	if slices.Contains(noEffort, session) || slices.Contains(noEffort, strings.TrimSuffix(session, OneMillionSuffix)) {
		return ""
	}
	return effort
}
