package models

import (
	"cmp"
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/shannon0321/jarvis/server/internal/approval"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// LauncherControl connects the settings tool to the Web editor's transactions
// and the Manager's native owner approval coordinator.
type LauncherControl struct {
	LocalModels  func(ctx context.Context, name, want string) (string, proto.LauncherModels, error)
	Approve      func(context.Context, proto.Interaction, approval.Operation) (approval.Outcome, error)
	Random       func(int) string
	Validate     func(context.Context, LauncherInput) error
	CheckContext func(context.Context, LauncherInput, *StoredLauncher, StoredLauncher) error
	Save         func(context.Context, LauncherInput, *StoredLauncher) (StoredLauncher, error)
	Delete       func(context.Context, string, string) (bool, int, error)
	Taken        func(context.Context, []StoredLauncher, string) bool
	// Main is the launcher the main conversation runs on: removing it would leave the main conversation nothing to run
	// on, so remove refuses it until the main conversation is switched to another (assistant.launcher checks that one).
	Main func(context.Context) string

	// Seal checks and seals an approved input's key references before Save, as POST and PUT /api/v1/launchers do.
	Seal func(context.Context, *LauncherInput, bool) error
	// Lock is the models lock that launchers.hidden changes under (RestoreLauncher).
	Lock sync.Locker
	// ImportPreview and Import are GET and POST /api/v1/launchers/import: a computer's shell aliases as providers,
	// their keys read from that computer, never from the call.
	ImportPreview func(context.Context, string, string) ([]ImportedProvider, error)
	Import        func(context.Context, ImportRequest) (ImportResult, error)
}

// mainLauncher: name is the launcher the main conversation runs on.
func (c LauncherControl) mainLauncher(ctx context.Context, name string) bool {
	return c.Main != nil && name != "" && c.Main(ctx) == name
}

func LauncherSetting() assistantwire.Setting {
	return assistantwire.Setting{Key: "launchers", Title: "Launchers", Actions: []string{"list", "get", "add", "set", "sync", "remove", "test", "restore", "import"},
		DryRun: assistantwire.DryRunCardPreview,
		About:  "Get {name} for a local CLI's model IDs and efforts or a managed gateway's details. List shows managed gateways, counts and hidden shell launchers. Use describe for approval and protected input.",
		Value:  "{name, display_name?, share?, scope_machines?, own_service?, catalog_only?, delivery?, base_url?, key_mode?, models?, tier models, speed?, context_policy?, model_context_policies?, proxy?, timeout_ms?, header_names?, env_names?, machine_key_modes?}; context policies take positive integer context_window_tokens and auto_compact_tokens; omit either to inherit. Add also needs model (share: selected defaults own_service to use unless set); test takes {name, models?} (up to 8, at once, 8 s each); restore {name}; import {machine, alias?, hide_aliases?}. Never supply credentials."}
}

// Only public fields travel in the settings tool. In particular neither
// LauncherInput nor a stored provider can be deserialized from a tool call.
type launcherPatch struct {
	Name       string    `json:"name"`
	Display    *string   `json:"display_name"`
	Kind       string    `json:"kind"`
	Agent      string    `json:"agent"`
	API        string    `json:"api"`
	Auth       string    `json:"auth"`
	Model      string    `json:"model"`
	Base       *string   `json:"base_url"`
	KeyMode    string    `json:"key_mode"`
	Share      *string   `json:"share"`
	Machines   *[]string `json:"scope_machines"`
	Delivery   *string   `json:"delivery"`
	OwnService *string   `json:"own_service"`
	Catalog    *bool     `json:"catalog_only"`
	launcherFields
}

func parseLauncherCall(raw []byte) (string, launcherPatch, bool) {
	var req struct {
		Key    string          `json:"key"`
		Action string          `json:"action"`
		Value  json.RawMessage `json:"value"`
		ID     string          `json:"id"`
	}
	var v launcherPatch
	strict := jsonv2.RejectUnknownMembers(true)
	if len(raw) > 1<<20 || jsonv2.Unmarshal(raw, &req, strict) != nil || req.Key != "launchers" {
		return "", v, false
	}
	if req.ID != "" {
		if len(req.Value) != 0 || !slices.Contains([]string{"get", "remove", "sync"}, req.Action) {
			return "", v, false
		}
		v.Name = req.ID
	}
	var fields map[string]json.RawMessage
	if len(req.Value) > 0 {
		if jsonv2.Unmarshal(req.Value, &v, strict) != nil || json.Unmarshal(req.Value, &fields) != nil || len(fields) == 0 {
			return "", v, false
		}
		for k, r := range fields {
			if string(r) == "null" || (req.Action != "add" && slices.Contains([]string{"agent", "kind", "auth", "api", "model"}, k)) {
				return "", v, false
			}
		}
	}
	switch req.Action {
	case "", "list":
		return "list", v, len(req.Value) == 0 && req.ID == ""
	case "get":
		return "get", v, len(fields) <= 1 && (len(fields) == 0 || v.Name != "")
	case "remove", "sync":
		return req.Action, v, v.Name != "" && len(fields) <= 1
	case "add", "set":
		if req.Action == "set" && v.Name != "" && v.Speed != nil && len(fields) == 2 {
			return "speed", v, true
		}
		if !ValidManagedLauncherName(v.Name) || len(fields) < 2 || v.Base != nil && CheckGateway(*v.Base) != nil {
			return "", v, false
		}
		if req.Action == "add" && (v.Base == nil || v.Model == "" || v.Kind == "api" && v.Agent != "") {
			return "", v, false
		}
		if fields["key_mode"] != nil && v.KeyMode != "owner" && v.KeyMode != "placeholder" && v.KeyMode != "reference" {
			return "", v, false
		}
		return req.Action, v, v.launcherFields.valid()
	}
	return "", v, false
}

func publicGateway(base string) string {
	if CheckGateway(base) != nil {
		return ""
	}
	return base
}

func launcherSummary(l StoredLauncher) map[string]any {
	key := "unset"
	if l.KeySealed != "" {
		key = "set"
	}
	base := publicGateway(l.BaseURL)
	return withEditorFields(l, map[string]any{"name": l.Name, "display_name": l.DisplayName, "kind": cmp.Or(l.Kind, "launcher"), "agent": l.AgentType(), "api": l.API,
		"base_url": base, "model": l.Model, "api_key": key, "catalog_only": l.CatalogOnly, "share": l.EffectiveShare(),
		"scope_machines": append([]string{}, l.ScopeMachines...), "delivery": l.EffectiveDelivery(), "own_service": l.EffectiveOwnService(), "model_count": len(l.Models),
		"headers": sealedState(l.HeadersSealed), "env": sealedState(l.EnvSealed),
		"default_in_catalog": slices.ContainsFunc(l.Models, func(m proto.ProviderModel) bool { return m.ID == l.Model })})
}

func launcherJSON(value any) string {
	b, _ := json.Marshal(value)
	return string(b)
}

func launcherResult(value any) proto.ToolResult {
	result := launcherJSON(value)
	out := proto.TextResult(result, false)
	out.StructuredContent = json.RawMessage(result)
	return out
}

func localLauncherResult(name, machine, speed string, catalog proto.LauncherModels) proto.ToolResult {
	type model struct {
		ID            string            `json:"id"`
		Speeds        []string          `json:"speeds,omitempty"`
		Efforts       []string          `json:"efforts,omitempty"`
		DefaultEffort string            `json:"default_effort,omitempty"`
		Resolved      string            `json:"resolved,omitempty"`
		Variants      map[string]string `json:"variants,omitempty"`
	}
	rows := make([]model, 0, len(catalog.Models))
	for _, m := range catalog.Models {
		rows = append(rows, model{m.ID, m.Speeds, m.Efforts, m.DefaultEffort, m.Resolved, m.Variants})
	}
	return launcherResult(map[string]any{"name": name, "machine": machine, "agent": catalog.Agent, "models": rows, "speed": speed, "locked": catalog.Locked})
}

func (d *Domain) ManageLaunchers(ctx context.Context, call assistantwire.ToolCall, raw json.RawMessage, c LauncherControl, lang i18n.Lang) proto.ToolResult {
	var asked struct {
		Action string `json:"action"`
	}
	if json.Unmarshal(raw, &asked) == nil && asked.Action == "describe" {
		return proto.TextResult(prompts.SettingsLaunchers(), false)
	}
	if req, test, ok := parseProbe(raw); test && ok {
		return d.probeLauncher(ctx, call.MachineID, req)
	}
	if res, done := d.launcherExtras(ctx, call, raw, c, lang); done {
		return res
	}
	action, v, ok := parseLauncherCall(raw)
	if !ok {
		return proto.TextResult("invalid_launcher_request", true)
	}
	list, err := d.ReadStoredLaunchers(ctx)
	if err != nil {
		return proto.TextResult("launcher_store_unavailable", true)
	}
	if action == "list" || action == "get" && v.Name == "" {
		out := make([]map[string]any, 0, len(list))
		for _, l := range list {
			out = append(out, launcherSummary(l))
		}
		return launcherResult(d.withHidden(ctx, map[string]any{"launchers": out}))
	}
	i := slices.IndexFunc(list, func(l StoredLauncher) bool { return l.Name == v.Name })
	if action == "get" {
		if i >= 0 {
			return launcherResult(d.launcherDetail(ctx, list[i]))
		}
		machine, catalog, err := c.LocalModels(ctx, v.Name, call.MachineID)
		if err != nil {
			return proto.TextResult(i18n.English(err), true)
		}
		return localLauncherResult(v.Name, machine, d.LocalSpeed(ctx, v.Name), catalog)
	}
	if action == "speed" {
		if i >= 0 {
			action = "set"
		} else {
			if approval.Settings(ctx) == approval.OwnerOnly {
				return proto.TextResult("launcher_not_managed", true)
			}
			if err := d.SetLocalSpeed(ctx, c, v.Name, call.MachineID, *v.Speed); err != nil {
				return proto.TextResult(i18n.English(err), true)
			}
			return launcherResult(map[string]any{"name": v.Name, "speed": *v.Speed})
		}
	}
	var old *StoredLauncher
	if i >= 0 {
		old = &list[i]
	} else if action != "add" {
		return proto.TextResult("launcher_not_managed", true)
	}
	if action == "add" && (old != nil || c.Taken(ctx, list, v.Name)) {
		return proto.TextResult("launcher_name_taken", true)
	}
	in := v.input(old)
	if action == "remove" && c.mainLauncher(ctx, v.Name) {
		return proto.TextResult("main_launcher_in_use", true)
	}
	if action == "sync" {
		return d.syncResult(ctx, c, *old)
	}
	if action != "remove" {
		if err := c.Validate(ctx, v.pending(in)); err != nil { // what the owner will type stands in
			if refusal, ok := contextpolicy.RefusalResult(err); ok {
				return refusal
			}
			return proto.TextResult("invalid_launcher_settings", true)
		}
	}
	if action == "set" && v.Base == nil && v.KeyMode == "" && !v.needsCard() && approval.Settings(ctx) != approval.OwnerOnly {
		saved, err := c.Save(ctx, in, old)
		if err != nil {
			if refusal, ok := contextpolicy.RefusalResult(err); ok {
				return refusal
			}
			return proto.TextResult("launcher_update_failed", true)
		}
		return launcherResult(map[string]any{"before": launcherSummary(*old), "after": launcherSummary(saved)})
	}
	if action == "add" && v.KeyMode == "" {
		v.KeyMode = "owner"
	}
	if v.KeyMode == "placeholder" {
		host := GatewayHost(in.BaseURL)
		ip, _ := netip.ParseAddr(host)
		if host != "localhost" && !ip.IsLoopback() {
			return proto.TextResult("loopback_gateway_required", true)
		}
	}
	var proposed StoredLauncher
	if action == "remove" {
		proposed = *old
	} else {
		proposed, err = d.PrepareLauncher(v.pending(in), old, pendingSeal)
		if err == nil {
			err = c.CheckContext(ctx, in, old, proposed)
		}
		if err != nil {
			if refusal, ok := contextpolicy.RefusalResult(err); ok {
				return refusal
			}
			return proto.TextResult("invalid_launcher_settings", true)
		}
	}
	ix := launcherApproval(lang, action, v.KeyMode, old, proposed)
	v.toCard(&ix, action, lang)
	ix.ID, ix.MachineID, ix.SessionID = "ix_"+c.Random(16), call.MachineID, call.SessionID
	ix.CreatedAt = d.now()
	ix.ExpiresAt = ix.CreatedAt.Add(15 * time.Minute)
	apply := func(ctx context.Context, values map[string]string) (string, error) {
		if action == "remove" {
			if c.mainLauncher(ctx, v.Name) { // the main conversation moved onto it while the card waited
				return "", approval.ErrStale
			}
			_, status, err := c.Delete(ctx, v.Name, old.Revision())
			if err != nil {
				if errors.Is(err, approval.ErrStale) {
					return "", err
				}
				if status == 409 {
					return "", approval.ErrNotApplied
				}
				return "", errors.New("launcher_delete_failed")
			}
			return launcherJSON(map[string]any{"deleted": v.Name}), nil
		}
		if c.Validate(ctx, in) != nil {
			return "", approval.ErrStale
		}
		approved := in
		switch v.KeyMode {
		case "owner":
			key := strings.TrimSpace(values["api_key"])
			if key == "" || strings.IndexFunc(key, unicode.IsControl) >= 0 {
				return "", approval.ErrNotApplied
			}
			approved.APIKey = &key
		case "placeholder":
			local := "local"
			approved.APIKey = &local
		case "reference":
			ref, ok := typedValue(values, "api_key_reference")
			if !ok {
				return "", approval.ErrNotApplied
			}
			approved.APIKeyReference = &ref
		}
		if !v.fill(&approved, values) || c.Seal(ctx, &approved, old != nil) != nil {
			return "", approval.ErrNotApplied
		}
		if old != nil && approved.APIKey != nil && c.mainLauncher(ctx, v.Name) {
			// The main conversation runs on it: the new key (and gateway) answer before they are saved.
			if res := d.TestProvider(ctx, ProbeInput{Name: v.Name, BaseURL: approved.BaseURL, APIKey: *approved.APIKey}); !res.OK {
				return launcherJSON(map[string]any{"saved": false, "refused": "main_launcher_check_failed", "check": res}), nil
			}
		}
		saved, err := c.Save(ctx, approved, old)
		if err != nil {
			if errors.Is(err, approval.ErrStale) {
				return "", err
			}
			if code, details := contextpolicy.ErrorDetails(err); code != "" {
				return launcherJSON(map[string]any{"saved": false, "code": code, "details": details}), nil
			}
			return "", errors.New("launcher_save_failed")
		}
		updated, err := d.syncLauncher(ctx, c, saved)
		if err != nil {
			return launcherJSON(map[string]any{"saved": launcherSummary(saved), "sync": "failed"}), nil
		}
		return launcherJSON(map[string]any{"saved": launcherSummary(updated), "sync": "ok"}), nil
	}
	out, err := c.approve(ctx, ix, apply)
	if err != nil {
		return proto.TextResult("launcher_approval_failed", true)
	}
	result := proto.TextResult(out.Text, false)
	if json.Valid([]byte(out.Text)) {
		result.StructuredContent = json.RawMessage(out.Text)
	}
	return result
}

// Rehydrate the Web editor's required replacement fields; all optional
// settings remain patches. The save lock checks this exact revision.
func SpeedInput(old StoredLauncher, speed string) LauncherInput {
	return (launcherPatch{Name: old.Name, launcherFields: launcherFields{Speed: &speed}}).input(&old)
}

func (v launcherPatch) input(old *StoredLauncher) LauncherInput {
	in := LauncherInput{Name: v.Name, DisplayName: v.Display, Kind: v.Kind, Agent: v.Agent, API: v.API, Auth: v.Auth, Model: v.Model, CatalogOnly: v.Catalog,
		ScopeInput: ScopeInput{Share: v.Share, ScopeMachines: v.Machines, Delivery: v.Delivery, OwnService: v.OwnService}}
	if old != nil {
		in.ExpectedRevision = old.Revision()
		in.Kind, in.Agent, in.API, in.Auth = old.Kind, old.Agent, old.API, old.Auth
		in.Model, in.SmallModel, in.SubagentModel = old.Model, old.SmallModel, old.SubagentModel
		in.CustomModel, in.CustomModelName, in.CustomModelDescription = old.CustomModel, old.CustomModelName, old.CustomModelDescription
		in.BaseURL, in.Args = old.BaseURL, old.Args
	} else {
		if v.OwnService == nil && v.Share != nil && *v.Share == ShareSelected {
			use := proto.OwnServiceUse
			in.OwnService = &use
		}
		if v.Catalog != nil && *v.Catalog {
			in.Models = &[]proto.ProviderModel{{ID: v.Model}}
		}
	}
	if v.Base != nil {
		in.BaseURL = *v.Base
	}
	v.launcherFields.apply(&in, old)
	return in
}

func (c LauncherControl) approve(ctx context.Context, ix proto.Interaction, apply func(context.Context, map[string]string) (string, error)) (approval.Outcome, error) {
	if approval.Settings(ctx) == approval.Direct && len(ix.Fields) == 0 {
		text, err := apply(ctx, nil)
		return approval.Outcome{Text: text}, err
	}
	return c.Approve(ctx, ix, approval.Operation{NativeOnly: true, Apply: func(ctx context.Context, r proto.Resolution) (string, error) {
		if !r.UserAllowed() {
			return "", approval.ErrStale
		}
		return apply(ctx, r.Values)
	}})
}

func launcherApproval(lang i18n.Lang, action, mode string, old *StoredLauncher, l StoredLauncher) proto.Interaction {
	ix := proto.Interaction{Kind: proto.IxPermission, ToolName: approval.LauncherTool, ToolTitle: i18n.T(lang, "assistant-settings_tool.title_launcher"), Private: true}
	key := i18n.T(lang, "assistant-settings_tool.launcher_keep")
	switch mode {
	case "owner":
		key = i18n.T(lang, "assistant-settings_tool.launcher_enter")
		ix.Fields = []proto.Field{{Key: "api_key", Label: i18n.T(lang, "assistant-settings_tool.launcher_key"), Secret: true}}
	case "placeholder":
		key = i18n.T(lang, "assistant-settings_tool.launcher_placeholder")
	case "reference":
		key = i18n.T(lang, "assistant-launcher_tool.reference")
		ix.Fields = []proto.Field{{Key: "api_key_reference", Label: i18n.T(lang, "assistant-launcher_tool.field_reference"), Secret: true}}
	}
	if action == "remove" {
		ix.Summary = i18n.T(lang, "assistant-settings_tool.launcher_remove", i18n.Args{"name": l.Name, "url": publicGateway(l.BaseURL)})
		return ix
	}
	change := i18n.T(lang, "assistant-settings_tool.launcher_add")
	if old != nil {
		change = i18n.T(lang, "assistant-settings_tool.launcher_change", i18n.Args{"url": publicGateway(old.BaseURL)})
	}
	ix.Summary = i18n.T(lang, "assistant-settings_tool.launcher_save", i18n.Args{
		"action": change, "name": l.Name, "display": l.DisplayName, "url": l.BaseURL, "key": key, "agent": l.AgentType(), "api": l.API, "model": l.Model,
		"scope": l.EffectiveShare(), "machines": strings.Join(l.ScopeMachines, ", "), "delivery": l.EffectiveDelivery(), "catalog": l.CatalogOnly})
	return ix
}

func (d *Domain) syncResult(ctx context.Context, c LauncherControl, old StoredLauncher) proto.ToolResult {
	saved, err := d.syncLauncher(ctx, c, old)
	if err != nil {
		return proto.TextResult("launcher_sync_failed", true)
	}
	return proto.TextResult(launcherJSON(map[string]any{"sync": "ok", "launcher": launcherSummary(saved)}), false)
}

func (d *Domain) syncLauncher(ctx context.Context, c LauncherControl, old StoredLauncher) (StoredLauncher, error) {
	found := d.DiscoverProvider(ctx, ProbeInput{Name: old.Name})
	if found.Error != "" || len(found.Models) == 0 {
		return old, approval.ErrNotApplied
	}
	// Match the editor: preserve hand-edited rows, fill missing metadata
	// and add newly discovered models. Never publish partial pagination.
	rows := slices.Clone(old.Models)
	byID := make(map[string]int, len(rows))
	for i, m := range rows {
		byID[m.ID] = i
	}
	for _, m := range found.Models {
		if i, ok := byID[m.ID]; ok {
			rows[i] = mergeDiscoveredMetadata(rows[i], m)
		} else {
			rows = append(rows, m)
		}
	}
	in := launcherPatch{Name: old.Name}.input(&old)
	in.Models = &rows
	if err := in.Check(); err != nil {
		return old, err
	}
	return c.Save(ctx, in, &old)
}
