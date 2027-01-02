package models

import (
	"cmp"
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/approval"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// launcherExtras answers the launchers calls of the Web editor's later settings: one that carries a credential, import
// and restore. done false for any other call.
func (d *Domain) launcherExtras(ctx context.Context, call assistantwire.ToolCall, raw json.RawMessage, c LauncherControl, lang i18n.Lang) (res proto.ToolResult, done bool) {
	if secretInArguments(raw) {
		return proto.TextResult("secret_in_arguments", true), true
	}
	if req, isImport, ok := parseImport(raw); isImport {
		if !ok {
			return ValidationToolResult(&proto.ValidationError{
				Code: "invalid_request",
				Issues: []proto.ValidationIssue{{
					Field:   "value",
					Code:    "invalid_import_request",
					Message: "import requires {\"machine\":\"<id>\",\"alias\"?:...,\"hide_aliases\"?:bool} (hide_aliases requires alias).",
				}},
			}), true
		}
		return d.importShellAlias(ctx, call, req, c, lang), true
	}
	if name, isRestore, ok := parseRestore(raw); isRestore {
		if !ok {
			return ValidationToolResult(&proto.ValidationError{
				Code: "invalid_request",
				Issues: []proto.ValidationIssue{{
					Field:   "value.name",
					Code:    "invalid_restore_request",
					Message: "restore requires {\"name\":\"<launcher>\"} or id.",
				}},
			}), true
		}
		return d.restoreHidden(ctx, c, name), true
	}
	return res, false
}

// parseRestore reads a launchers restore call: {"name"} as its value or the name as its id.
func parseRestore(raw []byte) (name string, isRestore, ok bool) {
	var call struct {
		Key    string          `json:"key"`
		Action string          `json:"action"`
		Value  json.RawMessage `json:"value"`
		ID     string          `json:"id"`
	}
	if len(raw) > 1<<20 || json.Unmarshal(raw, &call) != nil || call.Action != "restore" {
		return "", false, false
	}
	var v struct {
		Name string `json:"name"`
	}
	switch {
	case call.Key != "launchers" || call.ID != "" && len(call.Value) != 0:
		return "", true, false
	case call.ID != "":
		v.Name = call.ID
	case jsonv2.Unmarshal(call.Value, &v, jsonv2.RejectUnknownMembers(true)) != nil:
		return "", true, false
	}
	name = strings.TrimSpace(v.Name)
	return name, true, name != ""
}

// withHidden adds the hidden rc-file and PATH launchers (restore's names) to a launchers list, when they can be read.
func (d *Domain) withHidden(ctx context.Context, listed map[string]any) map[string]any {
	if hidden, err := d.ReadHiddenLaunchers(ctx); err == nil {
		listed["hidden"] = append([]string{}, hidden...)
	}
	return listed
}

// launcherDetail is a launchers get: the summary with the model IDs and the computers that have a key of their own
// (only by name, as stored now; none named when they cannot be read).
func (d *Domain) launcherDetail(ctx context.Context, l StoredLauncher) map[string]any {
	out := launcherSummary(l)
	ids, own := []string{}, []string{}
	for _, m := range l.Models {
		ids = append(ids, m.ID)
	}
	keys, _ := d.ReadMachineKeys(ctx)
	for _, k := range keys {
		if k.Launcher == l.Name {
			own = append(own, k.Machine)
		}
	}
	slices.Sort(own)
	out["models"], out["key_machines"] = ids, own
	return out
}

// importTimeout bounds reading a computer's aliases and importing one, as the import routes do.
const importTimeout = 30 * time.Second

// importCall is a launchers import: without an alias the computer's importable shell aliases, with one that alias
// imported once the owner approves the card.
type importCall struct {
	Machine     string `json:"machine"`
	Alias       string `json:"alias"`
	HideAliases bool   `json:"hide_aliases"`
}

// parseImport reads a launchers import call; isImport false for any other action. hide_aliases needs an alias.
func parseImport(raw []byte) (req importCall, isImport, ok bool) {
	var call struct {
		Key    string          `json:"key"`
		Action string          `json:"action"`
		Value  json.RawMessage `json:"value"`
	}
	if len(raw) > 1<<20 || json.Unmarshal(raw, &call) != nil || call.Action != "import" {
		return req, false, false
	}
	if call.Key != "launchers" || len(call.Value) == 0 || jsonv2.Unmarshal(call.Value, &req, jsonv2.RejectUnknownMembers(true)) != nil {
		return req, true, false
	}
	req.Machine, req.Alias = strings.TrimSpace(req.Machine), strings.TrimSpace(req.Alias)
	return req, true, req.Machine != "" && (req.Alias != "" || !req.HideAliases)
}

// importRow is one provider of an import list as the call shows it: never a key, header or variable value.
func importRow(p ImportedProvider) map[string]any {
	hide := map[string]string{}
	for _, src := range p.Sources {
		hide[src.Alias] = src.Hide
	}
	key := "unset"
	if p.HasKey {
		key = "set"
	}
	row := map[string]any{"name": p.Name, "aliases": p.Aliases, "base_url": publicGateway(p.BaseURL), "model": p.Model,
		"model_count": len(p.Models), "api_key": key, "hide": hide}
	for k, v := range map[string]string{"create_as": p.CreateAs, "existing": p.Existing} {
		if v != "" {
			row[k] = v
		}
	}
	if len(p.EnvNames) > 0 {
		row["env_names"] = p.EnvNames
	}
	if p.HasHeaders {
		row["headers"] = "set"
	}
	return row
}

// importShellAlias lists a computer's importable shell aliases, or imports one once the owner approves the card: the
// same path as Settings › Model providers › Import, its key read from the computer, never from the call.
func (d *Domain) importShellAlias(ctx context.Context, call assistantwire.ToolCall, req importCall, c LauncherControl, lang i18n.Lang) proto.ToolResult {
	read, cancel := context.WithTimeout(ctx, importTimeout)
	defer cancel()
	found, err := c.ImportPreview(read, req.Machine, req.Alias)
	if err != nil {
		return proto.TextResult("launcher_import_unavailable", true)
	}
	if req.Alias == "" {
		rows := make([]map[string]any, 0, len(found))
		for _, p := range found {
			rows = append(rows, importRow(p))
		}
		return proto.TextResult(launcherJSON(map[string]any{"machine": req.Machine, "providers": rows}), false)
	}
	i := slices.IndexFunc(found, func(p ImportedProvider) bool { return slices.Contains(p.Aliases, req.Alias) })
	if i < 0 {
		return proto.TextResult("import_alias_not_found", true)
	}
	p := found[i]
	ix := proto.Interaction{Kind: proto.IxPermission, ToolName: approval.LauncherTool, ToolTitle: i18n.T(lang, "assistant-settings_tool.title_launcher"), Private: true}
	args := i18n.Args{"alias": req.Alias, "machine": req.Machine, "name": cmp.Or(p.CreateAs, p.Name), "url": publicGateway(p.BaseURL), "model": p.Model}
	lines := []string{i18n.T(lang, "assistant-launcher_tool.import_new", args)}
	if p.Existing != "" {
		args["name"] = p.Existing
		lines[0] = i18n.T(lang, "assistant-launcher_tool.import_existing", args)
	}
	if p.HasKey {
		lines = append(lines, i18n.T(lang, "assistant-launcher_tool.import_key"))
	} else {
		lines = append(lines, i18n.T(lang, "assistant-launcher_tool.import_no_key"))
	}
	if req.HideAliases {
		lines = append(lines, i18n.T(lang, "assistant-launcher_tool.import_hide"))
	}
	ix.Summary = strings.Join(lines, "\n")
	ix.ID, ix.MachineID, ix.SessionID = "ix_"+c.Random(16), call.MachineID, call.SessionID
	ix.CreatedAt = d.now()
	ix.ExpiresAt = ix.CreatedAt.Add(15 * time.Minute)
	apply := func(ctx context.Context, _ map[string]string) (string, error) {
		ctx, cancel := context.WithTimeout(ctx, importTimeout)
		defer cancel()
		res, err := c.Import(ctx, ImportRequest{Machine: req.Machine, Alias: req.Alias, Providers: []string{p.Name}, HideAliases: req.HideAliases})
		if err != nil {
			return "", errors.New("launcher_import_failed")
		}
		return launcherJSON(map[string]any{"imported": res}), nil
	}
	out, err := c.approve(ctx, ix, apply)
	if err != nil {
		return proto.TextResult("launcher_approval_failed", true)
	}
	return proto.TextResult(out.Text, false)
}

// restoreHidden shows a hidden rc-file or PATH launcher again, as Settings › Model providers › Show again does.
func (d *Domain) restoreHidden(ctx context.Context, c LauncherControl, name string) proto.ToolResult {
	restored, err := d.RestoreLauncher(ctx, c.Lock, name)
	switch {
	case err != nil:
		return proto.TextResult("launcher_store_unavailable", true)
	case !restored:
		return proto.TextResult("launcher_not_hidden", true)
	}
	return proto.TextResult(launcherJSON(map[string]any{"restored": name}), false)
}
