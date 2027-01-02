package models

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"unicode"

	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// launcherFields are the provider settings of the Web editor a launchers call may set besides the scope: the models
// list, the tier models, the transport and the names of what the owner types on the card. A header's or variable's
// value and a computer's key never travel in the call (secretInArguments): the owner types each on the native card.
type launcherFields struct {
	ContextPolicy        *proto.ContextPolicy            `json:"context_policy"`
	ModelContextPolicies *map[string]proto.ContextPolicy `json:"model_context_policies"`

	Models        *[]launcherModel `json:"models"`
	SmallModel    *string          `json:"small_model"`
	SubagentModel *string          `json:"subagent_model"`
	SubagentForce *bool            `json:"subagent_force"`
	OpusModel     *string          `json:"opus_model"`
	SonnetModel   *string          `json:"sonnet_model"`
	HaikuModel    *string          `json:"haiku_model"`
	FableModel    *string          `json:"fable_model"`
	Proxy         *string          `json:"proxy"`
	NoProxy       *string          `json:"no_proxy"`
	TimeoutMS     *int             `json:"timeout_ms"`
	CompactWindow *int             `json:"compact_window"`
	MaxContext    *int             `json:"max_context"`
	Speed         *string          `json:"speed"`
	Effort        *string          `json:"effort"`
	// HeaderNames and EnvNames replace every request header and extra variable: the owner types each value on the
	// card; an empty list clears them.
	HeaderNames *[]string `json:"header_names"`
	EnvNames    *[]string `json:"env_names"`
	// MachineKeyModes: computer → owner (the owner types its own key on the card), reference (a secret reference
	// instead) or clear (it uses the provider's key again).
	MachineKeyModes map[string]string `json:"machine_key_modes"`
}

// launcherModel is one row of a models list: what it leaves out keeps the saved model's.
type launcherModel struct {
	ID              string    `json:"id"`
	Name            *string   `json:"name"`
	ContextWindow   *int      `json:"context_window"`
	MaxOutputTokens *int      `json:"max_output_tokens"`
	Efforts         *[]string `json:"efforts"`
	DefaultEffort   *string   `json:"default_effort"`
}

var machineKeyModes = []string{"owner", "reference", "clear"}

// credentialFields are LauncherInput's credentials: a launchers call never carries one.
var credentialFields = []string{"api_key", "api_key_reference", "headers", "env", "machine_keys", "machine_key_references"}

// secretInArguments: the call's value holds a credential field, a header or variable value with its name, or a
// computer's key where its key mode goes.
func secretInArguments(raw []byte) bool {
	var call struct {
		Value json.RawMessage `json:"value"`
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &call) != nil || json.Unmarshal(call.Value, &fields) != nil {
		return false
	}
	for k := range fields {
		if slices.ContainsFunc(credentialFields, func(c string) bool { return strings.EqualFold(k, c) }) {
			return true
		}
	}
	var f launcherFields
	_ = json.Unmarshal(call.Value, &f) // the strict parse refuses what does not fit
	for _, names := range []struct {
		list *[]string
		sep  string
	}{{f.HeaderNames, ":"}, {f.EnvNames, "="}} {
		if names.list != nil && slices.ContainsFunc(*names.list, func(n string) bool { return strings.Contains(n, names.sep) }) {
			return true
		}
	}
	for _, mode := range f.MachineKeyModes {
		if !slices.Contains(machineKeyModes, mode) {
			return true
		}
	}
	return false
}

// valid refuses a header or variable named twice (one card field each) and an unknown computer key mode.
func (f launcherFields) valid() bool {
	if f.HeaderNames != nil && len(uniqueFold(*f.HeaderNames)) != len(*f.HeaderNames) {
		return false
	}
	if f.EnvNames != nil && len(slices.Compact(slices.Sorted(slices.Values(*f.EnvNames)))) != len(*f.EnvNames) {
		return false
	}
	for m, mode := range f.MachineKeyModes {
		if strings.TrimSpace(m) == "" || !slices.Contains(machineKeyModes, mode) {
			return false
		}
	}
	return true
}

func uniqueFold(names []string) map[string]bool {
	seen := map[string]bool{}
	for _, n := range names {
		seen[strings.ToLower(n)] = true
	}
	return seen
}

// needsCard: the change waits for the owner's card, for values the owner types (headers, variables, computers' keys)
// or, as a base_url change does, for where requests go (the proxy and what bypasses it).
func (f launcherFields) needsCard() bool {
	return f.HeaderNames != nil || f.EnvNames != nil || len(f.MachineKeyModes) > 0 || f.Proxy != nil || f.NoProxy != nil
}

// apply writes the settings given into in; a models row starts from the saved model with its ID.
func (f launcherFields) apply(in *LauncherInput, old *StoredLauncher) {
	in.ContextPolicy, in.ModelContextPolicies = f.ContextPolicy, f.ModelContextPolicies
	if f.SmallModel != nil {
		in.SmallModel = *f.SmallModel
	}
	if f.SubagentModel != nil {
		in.SubagentModel = *f.SubagentModel
	}
	in.OpusModel, in.SonnetModel, in.HaikuModel, in.FableModel = f.OpusModel, f.SonnetModel, f.HaikuModel, f.FableModel
	in.Speed = f.Speed
	in.SubagentForce, in.Proxy, in.NoProxy, in.Effort = f.SubagentForce, f.Proxy, f.NoProxy, f.Effort
	in.TimeoutMS, in.CompactWindow, in.MaxContext = f.TimeoutMS, f.CompactWindow, f.MaxContext
	if f.Models == nil {
		return
	}
	var saved []proto.ProviderModel
	if old != nil {
		saved = old.Models
	}
	rows := make([]proto.ProviderModel, 0, len(*f.Models))
	for _, m := range *f.Models {
		row := proto.ProviderModel{ID: strings.TrimSpace(m.ID)}
		if i := slices.IndexFunc(saved, func(s proto.ProviderModel) bool { return s.ID == row.ID }); i >= 0 {
			row = saved[i]
		}
		if m.Name != nil {
			row.Name = *m.Name
		}
		if m.ContextWindow != nil {
			row.ContextWindow = *m.ContextWindow
		}
		if m.MaxOutputTokens != nil {
			row.MaxOutputTokens = *m.MaxOutputTokens
		}
		if m.Efforts != nil {
			row.Efforts = *m.Efforts
		}
		if m.DefaultEffort != nil {
			row.DefaultEffort = *m.DefaultEffort
		}
		rows = append(rows, row)
	}
	in.Models = &rows
}

// sealedState is how a launchers result shows a sealed secret: only whether it is there.
func sealedState(sealed string) string {
	if sealed != "" {
		return "set"
	}
	return "unset"
}

// withEditorFields adds the editor's settings a provider has (not empty) to its summary.
func withEditorFields(l StoredLauncher, out map[string]any) map[string]any {
	reports := map[string]contextpolicy.Report{}
	if l.ContextPolicy != nil {
		out["context_policy"] = l.ContextPolicy
		reports[""] = contextpolicy.Describe(contextpolicy.LauncherDefault, *l.ContextPolicy, nil, nil, nil)
	}
	if len(l.ModelContextPolicies) != 0 {
		out["model_context_policies"] = l.ModelContextPolicies
		for model, policy := range l.ModelContextPolicies {
			reports[model] = contextpolicy.Describe(contextpolicy.LauncherModelDefault, policy, nil, nil, nil)
		}
	}
	if l.Catalog != nil && len(l.Catalog.ContextModels) != 0 {
		out["context_models"] = l.Catalog.ContextModels
		for model, capability := range l.Catalog.ContextModels {
			policy := l.ModelContextPolicies[model]
			resolved, window, compact := contextpolicy.Inherit(
				contextpolicy.Layer{Policy: &policy, Source: contextpolicy.LauncherModelDefault},
				contextpolicy.Layer{Policy: l.ContextPolicy, Source: contextpolicy.LauncherDefault},
				contextpolicy.Layer{Policy: capability.Defaults, Source: contextpolicy.DirectoryDefault})
			report := contextpolicy.Describe(contextpolicy.LauncherModelDefault, resolved, nil, nil, &capability)
			report.WindowSource, report.AutoCompactSource = window, compact
			reports[model] = report
		}
	}
	if len(reports) != 0 {
		out["context"] = reports
	}
	for k, v := range map[string]any{"small_model": l.SmallModel, "subagent_model": l.SubagentModel, "opus_model": l.OpusModel, "sonnet_model": l.SonnetModel,
		"haiku_model": l.HaikuModel, "fable_model": l.FableModel, "proxy": l.Proxy, "no_proxy": l.NoProxy, "effort": l.Effort, "speed": l.Speed, "subagent_force": l.SubagentForce,
		"timeout_ms": l.TimeoutMS, "compact_window": l.CompactWindow, "max_context": l.MaxContext} {
		if v != "" && v != false && v != 0 {
			out[k] = v
		}
	}
	return out
}

// pendingSeal stands in for sealing while a card is prepared: nothing typed is there yet.
func pendingSeal(string) (string, error) { return "pending", nil }

// typedValue is what the owner typed into a card field: false when it is empty or holds a control character.
func typedValue(values map[string]string, key string) (string, bool) {
	v := strings.TrimSpace(values[key])
	return v, v != "" && strings.IndexFunc(v, unicode.IsControl) < 0
}

// toCard adds the protected inputs and the sentences of these fields to a save's card.
func (f launcherFields) toCard(ix *proto.Interaction, action string, lang i18n.Lang) {
	if action != "remove" {
		ix.Fields = append(ix.Fields, f.cardFields(lang)...)
		ix.Summary += f.cardLines(lang)
	}
}

// owedValue is one value the owner types on the card: its field key and its label.
type owedValue struct {
	key, label string
	args       i18n.Args
}

// owed are the values the owner types on the card for these fields, in card order.
func (f launcherFields) owed() []owedValue {
	var out []owedValue
	if f.HeaderNames != nil {
		for _, n := range *f.HeaderNames {
			out = append(out, owedValue{"header:" + n, "assistant-launcher_tool.field_header", i18n.Args{"name": n}})
		}
	}
	if f.EnvNames != nil {
		for _, n := range *f.EnvNames {
			out = append(out, owedValue{"env:" + n, "assistant-launcher_tool.field_env", i18n.Args{"name": n}})
		}
	}
	for _, m := range slices.Sorted(maps.Keys(f.MachineKeyModes)) {
		switch f.MachineKeyModes[m] {
		case "owner":
			out = append(out, owedValue{"machine_key:" + m, "assistant-launcher_tool.field_machine_key", i18n.Args{"machine": m}})
		case "reference":
			out = append(out, owedValue{"machine_key_reference:" + m, "assistant-launcher_tool.field_machine_reference", i18n.Args{"machine": m}})
		}
	}
	return out
}

// cardFields are the card's protected inputs for these fields.
func (f launcherFields) cardFields(lang i18n.Lang) []proto.Field {
	var out []proto.Field
	for _, v := range f.owed() {
		out = append(out, proto.Field{Key: v.key, Label: i18n.T(lang, v.label, v.args), Secret: true})
	}
	return out
}

// cardLines are the card's sentences on these fields, each on a line of its own.
func (f launcherFields) cardLines(lang i18n.Lang) string {
	var b strings.Builder
	line := func(key string, args i18n.Args) { b.WriteString("\n" + i18n.T(lang, key, args)) }
	if f.Proxy != nil && strings.TrimSpace(*f.Proxy) != "" {
		line("assistant-launcher_tool.proxy", i18n.Args{"proxy": strings.TrimSpace(*f.Proxy)})
	} else if f.Proxy != nil {
		line("assistant-launcher_tool.proxy_clear", nil)
	}
	if f.NoProxy != nil {
		line("assistant-launcher_tool.no_proxy", i18n.Args{"hosts": strings.TrimSpace(*f.NoProxy)})
	}
	if f.HeaderNames != nil && len(*f.HeaderNames) > 0 {
		line("assistant-launcher_tool.headers", i18n.Args{"names": strings.Join(*f.HeaderNames, ", ")})
	} else if f.HeaderNames != nil {
		line("assistant-launcher_tool.headers_clear", nil)
	}
	if f.EnvNames != nil && len(*f.EnvNames) > 0 {
		line("assistant-launcher_tool.env", i18n.Args{"names": strings.Join(*f.EnvNames, ", ")})
	} else if f.EnvNames != nil {
		line("assistant-launcher_tool.env_clear", nil)
	}
	var typed, cleared []string
	for _, m := range slices.Sorted(maps.Keys(f.MachineKeyModes)) {
		if f.MachineKeyModes[m] == "clear" {
			cleared = append(cleared, m)
		} else {
			typed = append(typed, m)
		}
	}
	if len(typed) > 0 {
		line("assistant-launcher_tool.machine_keys", i18n.Args{"machines": strings.Join(typed, ", ")})
	}
	if len(cleared) > 0 {
		line("assistant-launcher_tool.machine_keys_clear", i18n.Args{"machines": strings.Join(cleared, ", ")})
	}
	return b.String()
}

// fill writes what the owner typed into in: the headers and variables as lines, each computer's key or reference.
// false when a value is missing, empty or holds a control character: nothing is applied.
func (f launcherFields) fill(in *LauncherInput, values map[string]string) bool {
	lines := func(names *[]string, prefix, sep string) (*string, bool) {
		if names == nil {
			return nil, true
		}
		out := make([]string, 0, len(*names))
		for _, n := range *names {
			v, ok := typedValue(values, prefix+n)
			if !ok {
				return nil, false
			}
			out = append(out, n+sep+v)
		}
		joined := strings.Join(out, "\n")
		return &joined, true
	}
	headers, ok := lines(f.HeaderNames, "header:", ": ")
	env, ok2 := lines(f.EnvNames, "env:", "=")
	if !ok || !ok2 {
		return false
	}
	in.Headers, in.Env = headers, env
	if len(f.MachineKeyModes) == 0 {
		return true
	}
	in.MachineKeys, in.MachineKeyReferences = map[string]*string{}, map[string]*string{}
	for m, mode := range f.MachineKeyModes {
		switch mode {
		case "clear":
			in.MachineKeys[m] = new(string)
		case "owner":
			v, ok := typedValue(values, "machine_key:"+m)
			if !ok {
				return false
			}
			in.MachineKeys[m] = &v
		case "reference":
			v, ok := typedValue(values, "machine_key_reference:"+m)
			if !ok {
				return false
			}
			in.MachineKeyReferences[m] = &v
		}
	}
	return true
}

// pending is in with a stand-in for each value the owner will type, so the names, the computers and the runtime's
// support for headers are checked before the card.
func (f launcherFields) pending(in LauncherInput) LauncherInput {
	values := map[string]string{}
	for _, v := range f.owed() {
		values[v.key] = "pending"
	}
	f.fill(&in, values)
	return in
}
