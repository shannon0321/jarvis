package mcpsources

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	approvalops "github.com/shannon0321/jarvis/server/internal/approval"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

const maxSources = 64

func (d *Domain) Key() string { return Key }

func (d *Domain) Setting() assistantwire.Setting {
	return assistantwire.Setting{Key: Key, Title: "Custom MCP sources",
		Actions: []string{"list", "describe", "get", "set", "add", "remove", "revert", "import", "export"},
		About:   "Owner-approved MCP sources. Grant source:<id> or an exact tool name in tool_policy.",
		Value:   "A source definition or a version:1 document; describe shows the fields and the approval rules."}
}

type settingsArgs struct {
	Action string          `json:"action"`
	Key    string          `json:"key"`
	ID     string          `json:"id"`
	Value  json.RawMessage `json:"value"`
	DryRun bool            `json:"dry_run"`
}

type revert struct {
	Key     string   `json:"key"`
	Restore []target `json:"restore"`
}
type target struct {
	ID            string      `json:"id"`
	Revision      int64       `json:"revision,omitempty"`
	Source        *definition `json:"source,omitempty"`
	rotateSecrets bool
}

func (d *Domain) Owns(raw json.RawMessage) bool {
	var r revert
	return json.Unmarshal(raw, &r) == nil && r.Key == Key
}

func (d *Domain) Tool(ctx context.Context, call assistantwire.ToolCall, raw json.RawMessage) proto.ToolResult {
	var a settingsArgs
	if err := decode(raw, &a); err != nil {
		return settingsResult("", err)
	}
	if a.Action == "describe" {
		return settingsResult(prompts.RenderMCPSourceSettings(), nil)
	}
	st := d.deps.Store()
	if st == nil {
		return settingsResult("", i18n.Err("assistant-mcp_sources.store"))
	}
	rows, err := st.ExtensionBricks(ctx, db.BrickSource)
	if err != nil {
		return settingsResult("", err)
	}
	switch a.Action {
	case "list", "get", "":
		return settingsResult(d.view(rows, a.ID), nil)
	}
	if !d.deps.Main(ctx, call) {
		return settingsResult("", i18n.Err("assistant-mcp_sources.main"))
	}
	if a.Action == "export" {
		return settingsResult(d.export(rows, a.DryRun))
	}
	out, err := d.edit(ctx, call, st, rows, a)
	return settingsResult(out, err)
}

func settingsResult(out string, err error) proto.ToolResult {
	if err != nil {
		return proto.TextResult(i18n.English(err), true)
	}
	return proto.TextResult(out, false)
}

func (d *Domain) view(rows []db.ExtensionBrick, id string) string {
	type state struct {
		ID              string          `json:"id"`
		Active          json.RawMessage `json:"active,omitempty"`
		ActiveRevision  int64           `json:"active_revision,omitempty"`
		Pending         json.RawMessage `json:"pending,omitempty"`
		PendingRevision int64           `json:"pending_revision,omitempty"`
		PendingDigest   string          `json:"pending_digest,omitempty"`
		Activation      string          `json:"activation_state"`
		Paused          bool            `json:"paused"`
		PausedBy        string          `json:"paused_by,omitempty"`
		PausedReason    string          `json:"paused_reason,omitempty"`
		Tools           []string        `json:"tools,omitempty"`
	}
	sources := []state{}
	for _, b := range rows {
		if id != "" && b.ID != id || b.Body == "" && b.PendingDigest == "" {
			continue
		}
		live := b.PendingCardID != "" && d.deps.CardLive(b.PendingCardID)
		s := state{ID: b.ID, Activation: b.State(live), Paused: b.Paused, PausedBy: b.PausedBy, PausedReason: b.PausedReason}
		if b.Approved() {
			s.Active, s.ActiveRevision = json.RawMessage(b.Body), b.Revision
			var tools []declaredTool
			if json.Unmarshal([]byte(b.ToolCatalog), &tools) == nil {
				for _, t := range tools {
					s.Tools = append(s.Tools, t.Name)
				}
			}
		}
		if b.PendingDigest != "" {
			s.PendingRevision, s.PendingDigest = b.Revision+1, b.PendingDigest
			s.Pending = json.RawMessage(b.PendingBody)
		}
		sources = append(sources, s)
	}
	return jsonString(sources)
}

type effect struct {
	ID           string          `json:"id"`
	Before       json.RawMessage `json:"before,omitempty"`
	After        json.RawMessage `json:"after,omitempty"`
	Reasons      []string        `json:"approval_reasons,omitempty"`
	ToolsRemoved []string        `json:"tools_removed,omitempty"`
}

type proposal struct {
	DryRun           bool            `json:"dry_run,omitempty"`
	Saved            bool            `json:"saved,omitempty"`
	RequiresApproval bool            `json:"requires_approval"`
	Changes          []effect        `json:"changes"`
	Roles            json.RawMessage `json:"roles,omitempty"`
	PendingDiscovery []string        `json:"pending_discovery,omitempty"`
	Revert           *revert         `json:"revert_token,omitempty"`
}

type edit struct {
	old, next definition
	brick     db.ExtensionBrick
	change    db.SourceChange
}

func (d *Domain) edit(ctx context.Context, call assistantwire.ToolCall, st Store, rows []db.ExtensionBrick, a settingsArgs) (string, error) {
	desired, err := d.targets(a, rows)
	if err != nil {
		return "", err
	}
	current := make(map[string]db.ExtensionBrick, len(rows))
	for _, b := range rows {
		current[b.ID] = b
	}
	report := proposal{DryRun: a.DryRun, Changes: []effect{}}
	undo := revert{Key: Key}
	var edits []edit
	for _, target := range desired {
		b := current[target.ID]
		var old definition
		if b.Approved() {
			old, err = sourceFrom(b)
			if err != nil {
				return "", err
			}
		}
		if a.Action == "revert" && b.Revision != target.Revision ||
			a.Action == "add" && b.Body != "" {
			return "", db.ErrBrickChanged
		}
		e := edit{old: old, brick: b, change: db.SourceChange{ID: target.ID, Revision: b.Revision}}
		if target.Source != nil {
			e.next = *target.Source
			if e.next.ID != target.ID {
				return "", i18n.Err("assistant-mcp_sources.invalid")
			}
			if err := e.next.check(d.deps.Connector); err != nil {
				return "", err
			}
			e.change.Body = jsonString(e.next)
			if len(e.change.Body) > db.MaxBrickBody {
				return "", db.ErrBrickTooLarge
			}
			if old.ID != "" {
				e.change.Catalog = b.ToolCatalog
			}
		}
		reasons := approvalReasons(e, target.rotateSecrets)
		if e.change.Body == b.Body && len(reasons) == 0 && b.PendingCardID == "" {
			continue
		}
		fx := effect{ID: target.ID, After: json.RawMessage(e.change.Body), Reasons: reasons}
		if old.ID != "" {
			fx.Before = json.RawMessage(b.Body)
		}
		if target.Source == nil && old.ID != "" {
			var tools []declaredTool
			if json.Unmarshal([]byte(b.ToolCatalog), &tools) == nil {
				for _, tool := range tools {
					fx.ToolsRemoved = append(fx.ToolsRemoved, tool.Name)
				}
			}
		}
		report.Changes = append(report.Changes, fx)
		report.RequiresApproval = report.RequiresApproval || len(reasons) > 0
		if len(reasons) > 0 {
			report.PendingDiscovery = append(report.PendingDiscovery, target.ID)
		}
		undo.Restore = append(undo.Restore, targetFor(target.ID, b.Revision+1, old))
		edits = append(edits, e)
	}
	if len(edits) != 0 {
		changes := make([]db.SourceChange, 0, len(edits))
		for _, e := range edits {
			changes = append(changes, e.change)
		}
		report.Roles, err = d.effects(ctx, rows, changes)
		if err != nil {
			return "", err
		}
	}
	if a.DryRun || len(edits) == 0 {
		return jsonString(report), nil
	}
	report.Revert = &undo
	if report.RequiresApproval {
		return d.prepare(ctx, call, st, edits, report)
	}
	return d.save(ctx, st, edits, report, "", nil)
}

func (d *Domain) effects(ctx context.Context, rows []db.ExtensionBrick, changes []db.SourceChange) (json.RawMessage, error) {
	before, err := toolCatalog(rows)
	if err != nil {
		return nil, err
	}
	afterRows := slices.Clone(rows)
	for _, c := range changes {
		row := db.ExtensionBrick{ID: c.ID, Body: c.Body, ToolCatalog: c.Catalog, Revision: c.Revision + 1,
			Digest: db.BrickDigest(c.Body), ApprovedDigest: db.BrickDigest(c.Body)}
		pos := slices.IndexFunc(afterRows, func(b db.ExtensionBrick) bool { return b.ID == c.ID })
		if pos >= 0 {
			afterRows[pos] = row
		} else {
			afterRows = append(afterRows, row)
		}
	}
	slices.SortFunc(afterRows, func(a, b db.ExtensionBrick) int { return strings.Compare(a.ID, b.ID) })
	after, err := toolCatalog(afterRows)
	if err != nil {
		return nil, err
	}
	return d.deps.Effects(ctx, before, after)
}

func targetFor(id string, rev int64, def definition) target {
	t := target{ID: id, Revision: rev}
	if def.ID != "" {
		t.Source = &def
	}
	return t
}

func (d *Domain) targets(a settingsArgs, rows []db.ExtensionBrick) ([]target, error) {
	switch a.Action {
	case "revert":
		var token revert
		if err := decode(a.Value, &token); err != nil || token.Key != Key {
			return nil, i18n.Err("assistant-mcp_sources.invalid")
		}
		return checkTargets(token.Restore)
	case "remove":
		id := a.ID
		if id == "" {
			if err := decode(a.Value, &id); err != nil {
				return nil, err
			}
		}
		return checkTargets([]target{{ID: id}})
	case "set", "add", "import":
	default:
		return nil, i18n.Err("assistant-mcp_sources.invalid")
	}
	raw := a.Value
	if a.Action == "import" && len(raw) == 0 {
		f, err := os.Open(filepath.Join(d.deps.Home, "mcp.json"))
		if err != nil {
			return nil, err
		}
		defer f.Close()
		raw, err = io.ReadAll(io.LimitReader(f, maxSources*db.MaxBrickBody+1))
		if err != nil {
			return nil, err
		}
	}
	if len(raw) > maxSources*db.MaxBrickBody {
		return nil, db.ErrBrickTooLarge
	}
	var doc document
	if a.Action != "add" && decode(raw, &doc) == nil && doc.Version == 1 && doc.Sources != nil {
		seen := map[string]bool{}
		targets := make([]target, 0, len(doc.Sources))
		for _, src := range doc.Sources {
			targets = append(targets, targetFor(src.ID, 0, src))
			seen[src.ID] = true
		}
		if a.Action == "set" {
			for _, b := range rows {
				if !seen[b.ID] && (b.Body != "" || b.PendingDigest != "") {
					targets = append(targets, target{ID: b.ID})
				}
			}
		}
		return checkTargets(targets)
	}
	var src definition
	if a.Action == "import" || decode(raw, &src) != nil {
		return nil, i18n.Err("assistant-mcp_sources.invalid")
	}
	return checkTargets([]target{{ID: src.ID, Source: &src, rotateSecrets: a.Action == "set"}})
}

func checkTargets(targets []target) ([]target, error) {
	if len(targets) > maxSources {
		return nil, db.ErrBrickLimit
	}
	seen := map[string]bool{}
	for _, t := range targets {
		if !sourceID.MatchString(t.ID) || seen[t.ID] {
			return nil, i18n.Err("assistant-mcp_sources.source_id")
		}
		seen[t.ID] = true
	}
	return targets, nil
}

func approvalReasons(e edit, allowRotation bool) []string {
	before, after := e.old, e.next
	if after.ID == "" {
		return nil
	}
	var reasons []string
	if before.ID == "" || after.Transport != before.Transport {
		reasons = append(reasons, "transport")
	}
	if !slices.Equal(before.Command, after.Command) || !maps.Equal(before.Env, after.Env) {
		reasons = append(reasons, "command")
	}
	if before.URL != after.URL || !maps.Equal(before.Headers, after.Headers) {
		reasons = append(reasons, "url")
	}
	if !slices.Equal(before.AllowedHosts, after.AllowedHosts) {
		reasons = append(reasons, "allowed_hosts")
	}
	if !slices.Equal(before.ReadOnlyTools, after.ReadOnlyTools) {
		reasons = append(reasons, "read_only_tools")
	}
	if !slices.Equal(before.SecretEnv, after.SecretEnv) || !slices.Equal(before.SecretHeaders, after.SecretHeaders) ||
		allowRotation && e.brick.Body == e.change.Body && len(after.SecretEnv)+len(after.SecretHeaders) > 0 {
		reasons = append(reasons, "secret_grant")
	}
	if after.WorkComputers && !before.WorkComputers {
		reasons = append(reasons, "work_computers")
	}
	return reasons
}

func (d *Domain) prepare(ctx context.Context, call assistantwire.ToolCall, st Store, edits []edit, report proposal) (string, error) {
	id := "ix_" + d.deps.Random()
	changes := make([]db.SourceChange, 0, len(edits))
	var fields []proto.Field
	for _, e := range edits {
		changes = append(changes, e.change)
		fields = append(fields, secretFields(e.next.ID, "env", e.next.SecretEnv, e.old.SecretEnv)...)
		fields = append(fields, secretFields(e.next.ID, "header", e.next.SecretHeaders, e.old.SecretHeaders)...)
	}
	if err := st.StageExtensionSources(ctx, changes, id); err != nil {
		return "", err
	}
	discard := func(ctx context.Context, _ string) { _ = st.DiscardExtensionSources(ctx, id) }
	lang := d.deps.Language(ctx)
	now := d.deps.Now().UTC()
	ix := proto.Interaction{ID: id, MachineID: call.MachineID, SessionID: call.SessionID, Kind: proto.IxPermission,
		ToolName: "persona_settings", CreatedAt: now, ExpiresAt: now.Add(15 * time.Minute), Fields: fields,
		Summary: i18n.T(lang, "assistant-mcp_sources.card")}
	pinned := struct {
		Changes          []effect        `json:"changes"`
		Roles            json.RawMessage `json:"roles,omitempty"`
		PendingDiscovery []string        `json:"pending_discovery,omitempty"`
		Digest           string          `json:"digest,omitempty"`
	}{Changes: report.Changes, Roles: report.Roles, PendingDiscovery: report.PendingDiscovery}
	pinned.Digest = db.BrickDigest(jsonString(pinned))
	ix.ToolInput = json.RawMessage(jsonString(pinned))
	out, err := d.deps.Prepare(ctx, ix, approvalops.Operation{NativeOnly: true, Replacement: Key,
		Denied: i18n.T(lang, "assistant-mcp_sources.declined"), Unanswered: i18n.T(lang, "assistant-mcp_sources.declined"),
		Discard: discard, Apply: func(ctx context.Context, r proto.Resolution) (string, error) {
			if !r.UserAllowed() {
				return "", approvalops.ErrStale
			}
			return d.save(ctx, st, edits, report, id, r.Values)
		},
	})
	if err != nil {
		discard(context.WithoutCancel(ctx), "")
	}
	return out.Text, err
}

func fieldKey(id, kind, name string) string { return id + "." + kind + "." + name }

func secretFields(id, kind string, names, old []string) []proto.Field {
	fields := make([]proto.Field, 0, len(names))
	for _, name := range names {
		fields = append(fields, proto.Field{Key: fieldKey(id, kind, name), Label: id + " · " + name,
			Secret: true, Optional: slices.Contains(old, name)})
	}
	return fields
}

func (d *Domain) save(ctx context.Context, st Store, edits []edit, report proposal, card string, answers map[string]string) (string, error) {
	rows, err := st.ExtensionBricks(ctx, db.BrickSource)
	if err != nil {
		return "", err
	}
	byID := make(map[string]db.ExtensionBrick, len(rows))
	for _, b := range rows {
		byID[b.ID] = b
	}
	for _, e := range edits {
		change := e.change
		row := byID[change.ID]
		if row.Revision != change.Revision || card != "" && (row.PendingCardID != card || row.PendingDigest != db.BrickDigest(change.Body) || row.PendingBody != change.Body) {
			return "", approvalops.ErrStale
		}
	}
	changes := make([]db.SourceChange, 0, len(edits))
	for _, e := range edits {
		change := e.change
		if e.next.ID != "" {
			b := byID[change.ID]
			if !b.Approved() {
				b.ToolCatalog, b.SealedEnv, b.SealedHeaders = "", "", ""
			}
			change.Catalog = b.ToolCatalog
			var err error
			change.SealedEnv, err = d.seal(e.next.SecretEnv, e.next.ID, "env", b.SealedEnv, answers)
			if err != nil {
				return "", err
			}
			change.SealedHeaders, err = d.seal(e.next.SecretHeaders, e.next.ID, "header", b.SealedHeaders, answers)
			if err != nil {
				return "", err
			}
			if slices.Contains(report.PendingDiscovery, change.ID) && card != "" {
				// Open only after the owner approved this exact candidate. The temporary session supplies the first catalog.
				b.SealedEnv, b.SealedHeaders = change.SealedEnv, change.SealedHeaders
				deadline, cancel := context.WithTimeout(ctx, time.Duration(e.next.TimeoutSec)*time.Second)
				conn, err := d.connect(deadline, e.next, b)
				cancel()
				if err != nil {
					return "", err
				}
				change.Catalog = jsonString(*conn.catalog.Load())
				_ = conn.client.Close()
			}
		}
		changes = append(changes, change)
	}
	report.Roles, err = d.effects(ctx, rows, changes)
	if err != nil {
		return "", err
	}
	if err := st.SaveExtensionSources(ctx, changes, card); err != nil {
		if errors.Is(err, db.ErrBrickChanged) {
			return "", approvalops.ErrStale
		}
		return "", err
	}
	for _, c := range changes {
		d.retire(c.ID, c.Revision)
	}
	d.deps.Changed()
	report.Saved, report.PendingDiscovery = true, nil
	return jsonString(report), nil
}

func (d *Domain) export(rows []db.ExtensionBrick, dryRun bool) (string, error) {
	doc := document{Version: 1, Sources: []definition{}}
	for _, b := range rows {
		if b.Approved() {
			def, err := sourceFrom(b)
			if err != nil {
				return "", err
			}
			doc.Sources = append(doc.Sources, def)
		}
	}
	body := jsonString(doc)
	if dryRun {
		return body, nil
	}
	f, err := os.CreateTemp(d.deps.Home, ".mcp-*.json")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	_, err = fmt.Fprintln(f, body)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return "", err
	}
	return body, os.Rename(f.Name(), filepath.Join(d.deps.Home, "mcp.json"))
}
