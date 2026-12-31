package mcpsources

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	approvalops "github.com/shannon0321/jarvis/server/internal/approval"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/builtinmcp"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/readview"
)

const maxSources = 64

func (d *Domain) Key() string { return Key }

func (d *Domain) Setting() assistantwire.Setting {
	return assistantwire.Setting{Key: Key, Title: "Custom MCP sources",
		Actions: []string{"list", "describe", "get", "set", "add", "remove", "revert", "import", "export", "reload", "probe"},
		About:   "Owner-approved MCP sources. Grant source:<id> or an exact tool name in tool_policy.",
		Value:   "A source definition or a version:1 document; describe shows the fields and the approval rules."}
}

type settingsArgs struct {
	Action    string          `json:"action"`
	Key       string          `json:"key"`
	ID        string          `json:"id"`
	MachineID string          `json:"machine_id"`
	Value     json.RawMessage `json:"value"`
	DryRun    bool            `json:"dry_run"`
	// The schema's paging arguments. This key does not page, but models send them empty, and decode refuses undeclared ones.
	readview.Window
	Prefix string `json:"prefix"`
	bundle bool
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
	path          string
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
	if a.Action == "probe" {
		return d.probe(ctx, call, a)
	}
	if a.Action == "reload" {
		if !d.deps.Main(ctx, call) {
			return settingsResult("", i18n.Err("assistant-mcp_sources.main"))
		}
		if a.DryRun || len(a.Value) > 0 && !bytes.Equal(bytes.TrimSpace(a.Value), []byte("null")) {
			return settingsResult("", i18n.Err("assistant-mcp_sources.invalid"))
		}
		out, err := d.ReloadConfigured(ctx, a.ID, a.MachineID)
		if errors.Is(err, ErrReloadInactive) {
			err = i18n.Err("assistant-wiring.err_not_found")
		}
		if err != nil {
			return settingsResult("", err)
		}
		receipt := struct {
			assistantwire.MCPSourceReloadResult
			Discovered *discovery `json:"discovered_tools,omitempty"`
		}{MCPSourceReloadResult: out}
		row, _, err := d.deps.Store().ExtensionBrick(ctx, managerstore.BrickSource, out.ID)
		var catalog []declaredTool
		if err == nil && row.Approved() && !row.Paused && json.Unmarshal([]byte(row.ToolCatalog), &catalog) == nil &&
			slices.EqualFunc(out.Tools, catalog, func(name string, tool declaredTool) bool { return name == tool.Name }) {
			discovered := describeDiscovery(out.ID, catalog)
			receipt.Discovered = &discovered
		}
		return settingsResult(jsonString(receipt), nil)
	}
	st := d.deps.Store()
	if st == nil {
		return settingsResult("", i18n.Err("assistant-mcp_sources.store"))
	}
	rows, err := st.ExtensionBricks(ctx, managerstore.BrickSource)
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
	check := &importCheck{}
	out, err := d.edit(ctx, call, st, rows, a, check)
	res := settingsResult(out, err)
	if a.Action == "import" && (err == nil || err == check) {
		res.StructuredContent = json.RawMessage(jsonString(check.summary()))
	}
	return res
}

func settingsResult(out string, err error) proto.ToolResult {
	if err != nil {
		result := proto.TextResult(i18n.English(err), true)
		if issues := assistantwire.ValidationIssues(err); issues != nil {
			result.StructuredContent = json.RawMessage(jsonString(assistantwire.NewValidationReport(Key, issues)))
		}
		return result
	}
	return proto.TextResult(out, false)
}

func (d *Domain) view(rows []managerstore.ExtensionBrick, id string) string {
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
	DryRun           bool                `json:"dry_run,omitempty"`
	Saved            bool                `json:"saved,omitempty"`
	RequiresApproval bool                `json:"requires_approval"`
	Changes          []effect            `json:"changes"`
	Roles            json.RawMessage     `json:"roles,omitempty"`
	PendingDiscovery []string            `json:"pending_discovery,omitempty"`
	RolesOnDiscovery map[string][]string `json:"roles_on_discovery,omitempty"`
	Discovered       []sourceDiscovery   `json:"discovered_tools,omitempty"`
	importSummary
	Revert *revert `json:"revert_token,omitempty"`
}

// Candidate is a source whose inventory cannot be discovered before approval.
type Candidate struct {
	ID            string
	WorkComputers bool
}

// RoleChanges pairs the structured dry-run diff with the source-level access shown on the card.
type RoleChanges struct {
	Diff        json.RawMessage
	Added       map[string][]string
	OnDiscovery map[string][]string
}

type edit struct {
	preview       string
	kept          []string
	machine       string
	old, next     definition
	change        managerstore.SourceChange
	rotateSecrets bool
}

type sourceDiscovery struct {
	discovery
	Machine       string   `json:"machine,omitempty"`
	ReadOnlyTools []string `json:"read_only_tools"`
	ToolsThatAsk  int      `json:"tools_that_ask"`
}

func (e edit) reusesSecrets() bool {
	return !e.rotateSecrets && e.old.ID != "" && e.old.Transport == e.next.Transport && e.old.URL == e.next.URL &&
		slices.Equal(e.old.placement().IDs(), e.next.placement().IDs()) &&
		e.old.Script == e.next.Script && e.old.ScriptSHA256 == e.next.ScriptSHA256 &&
		slices.Equal(e.old.Args, e.next.Args) &&
		slices.Equal(e.old.Command, e.next.Command) && !slices.ContainsFunc(e.next.AllowedHosts, func(host string) bool {
		return !slices.Contains(e.old.AllowedHosts, host)
	})
}

// SetBuiltinMachine changes only the machine list of a built-in source. Its
// caller is the full-access Wiring action, which carries the owner's choice.
func (d *Domain) SetBuiltinMachine(ctx context.Context, id, machine string, enabled bool) ([]string, error) {
	st := d.deps.Store()
	if st == nil {
		return nil, i18n.Err("assistant-mcp_sources.store")
	}
	if id != builtinmcp.Android || machine == "" {
		return nil, i18n.Err("assistant-wiring.err_not_found")
	}
	row, _, err := st.ExtensionBrick(ctx, managerstore.BrickSource, id)
	if err != nil {
		return nil, err
	}
	def, err := sourceFrom(row)
	if err != nil {
		return nil, err
	}
	if def.ID != "" && (!def.isAndroid() || !row.Approved()) || row.PendingCardID != "" {
		return nil, managerstore.ErrBrickChanged
	}
	if def.ID == "" {
		def = definition{ID: id, Transport: builtin, MachineScope: assistantwire.MCPSourceMachine,
			Meta: metadata{Title: builtinmcp.AndroidName}, Approval: "ask", ReadOnlyTools: builtinmcp.AndroidReadOnly(),
			TimeoutSec: 120, IdleTimeoutSec: 300}
	}
	if slices.Contains(def.Machines, machine) == enabled {
		return def.Machines, nil
	}
	change := managerstore.SourceChange{ID: id, Revision: row.Revision, Catalog: row.ToolCatalog, Direct: true}
	if enabled {
		target := def
		target.MachineID = machine
		if err := d.nodeTarget(ctx, target); err != nil {
			return nil, err
		}
		probe, cancel := context.WithTimeout(ctx, 5*time.Second)
		var status proto.AndroidStatus
		err := d.deps.NodeCall(probe, machine, nodeproto.AndroidStatus, proto.AndroidStatusRequest{
			Enabled: true, Language: string(d.deps.Language(ctx)),
		}, &status)
		cancel()
		if err != nil {
			return nil, err
		}
		switch status.State {
		case proto.AndroidMissingADB, proto.AndroidMissingRuntime:
			// Keep the owner's enablement so the machine can show its missing dependency.
		default:
			deadline, cancel := context.WithTimeout(ctx, time.Duration(def.TimeoutSec)*time.Second)
			conn, err := d.connect(deadline, target, row)
			cancel()
			if err != nil {
				return nil, err
			}
			tools := *conn.catalog.Load()
			_ = conn.client.Close()
			if change.Catalog == "" || len(def.Machines) == 0 {
				change.Catalog = jsonString(tools)
			}
		}
		def.Machines = sorted(append(def.Machines, machine))
	} else {
		def.Machines = slices.DeleteFunc(def.Machines, func(id string) bool { return id == machine })
	}
	change.Body = jsonString(def)
	if err := st.SaveExtensionSources(ctx, []managerstore.SourceChange{change}, ""); err != nil {
		return nil, err
	}
	d.retire(id, row.Revision)
	d.deps.Changed()
	return def.Machines, nil
}

func (d *Domain) edit(ctx context.Context, call assistantwire.ToolCall, st Store, rows []managerstore.ExtensionBrick, a settingsArgs, check *importCheck) (string, error) {
	desired, err := d.targets(a, rows, check)
	if err != nil {
		return "", err
	}
	current := make(map[string]managerstore.ExtensionBrick, len(rows))
	for _, b := range rows {
		current[b.ID] = b
	}
	report := proposal{DryRun: a.DryRun, Changes: []effect{}}
	undo := revert{Key: Key}
	var edits []edit
	var candidates []Candidate
	var fields []proto.Field
	var needs bool
	mode := approvalops.Settings(ctx)
	seen := map[string]bool{}
	for _, target := range desired {
		if target.path != "" && seen[target.ID] {
			check.fault(target.path, i18n.Err("assistant-mcp_sources.source_id"))
			continue
		}
		seen[target.ID] = true
		b := current[target.ID]
		var old definition
		if b.Approved() {
			old, err = sourceFrom(b)
			if err != nil {
				return "", err
			}
		}
		if old.isAndroid() {
			return "", invalidField("$.id", "invalid")
		}
		if a.Action == "revert" && b.Revision != target.Revision ||
			a.Action == "add" && b.Body != "" {
			return "", managerstore.ErrBrickChanged
		}
		e := edit{old: old, change: managerstore.SourceChange{ID: target.ID, Revision: b.Revision}}
		stripped := false
		if target.Source != nil {
			e.next = *target.Source
			if target.path != "" {
				faults := len(check.issues)
				stripped = check.strip(target.path, &e.next)
				if len(check.issues) > faults {
					continue
				}
			}
			if err := d.checkEdit(ctx, &e); err != nil {
				if target.path != "" {
					var field fieldError
					if errors.As(err, &field) {
						check.fault(target.path+strings.TrimPrefix(field.path, "$"), field.error)
					} else {
						check.fault(target.path, err)
					}
					continue
				}
				return "", err
			}
			if old.ID != "" {
				e.change.Catalog = b.ToolCatalog
			}
		}
		// Saving what is in force again resumes a source the breaker paused. It keeps its secrets, so no card asks.
		resuming := b.Approved() && b.Paused && b.PausedBy == "breaker" && e.change.Body == b.Body
		e.rotateSecrets = target.rotateSecrets && e.change.Body == b.Body && !resuming
		reasons := approvalReasons(e)
		if stripped || a.Action == "import" && e.change.Body != b.Body {
			reasons = append(reasons, "import")
		}
		// Saving what is in force drops a change that waits, except on a marked call: it would go before the card.
		if e.change.Body == b.Body && len(reasons) == 0 && (b.PendingCardID == "" || mode == approvalops.OwnerOnly) && !resuming {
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
		needs = needs || len(reasons) > 0 || a.Action == "import" ||
			e.next.ID != "" && e.change.Body != b.Body
		if len(reasons) > 0 {
			report.PendingDiscovery = append(report.PendingDiscovery, target.ID)
			candidates = append(candidates, Candidate{ID: target.ID, WorkComputers: e.next.WorkComputers})
		}
		undo.Restore = append(undo.Restore, targetFor(target.ID, b.Revision+1, old))
		inputs, kept := e.secretFields()
		fields = append(fields, inputs...)
		e.kept = kept
		edits = append(edits, e)
	}
	if len(check.issues) != 0 {
		return "", check
	}
	owner := mode == approvalops.ByPolicy && d.ownerOnboardingTurn(ctx, call)
	if owner && len(edits) > 0 && a.Action != "import" && d.deps.Onboard != nil {
		safe, err := d.safeLocalOnboarding(ctx, edits)
		if err != nil {
			return "", err
		}
		if safe {
			needs = false
			report.PendingDiscovery = report.PendingDiscovery[:0]
			for i := range edits {
				edits[i].change.Direct = true
				report.PendingDiscovery = append(report.PendingDiscovery, edits[i].next.ID)
			}
		}
	}
	report.RequiresApproval = len(fields) > 0 || len(edits) > 0 && mode.RequiresApproval(needs || !owner)
	if a.Action == "import" || len(check.notices) != 0 {
		report.importSummary = check.summary()
	}
	var roles RoleChanges
	if len(edits) != 0 {
		changes := make([]managerstore.SourceChange, 0, len(edits))
		for _, e := range edits {
			changes = append(changes, e.change)
		}
		roles, err = d.effects(ctx, rows, changes, candidates)
		if err != nil {
			return "", err
		}
		report.Roles = roles.Diff
		report.RolesOnDiscovery = roles.OnDiscovery
	}
	if a.DryRun || len(edits) == 0 {
		return jsonString(report), nil
	}
	report.Revert = &undo
	if report.RequiresApproval {
		return d.prepare(ctx, call, st, edits, report, roles, fields)
	}
	return d.save(ctx, call, st, edits, report, "", nil)
}

func (d *Domain) safeLocalOnboarding(ctx context.Context, edits []edit) (bool, error) {
	var ids []string
	for _, e := range edits {
		if !e.next.passwordlessLoopback() || e.old.ID != "" && !e.old.passwordlessLoopback() {
			return false, nil
		}
		ids = append(ids, e.next.ID)
	}
	return d.deps.Onboard(ctx, ids)
}

func (d *Domain) checkEdit(ctx context.Context, e *edit) error {
	if e.next.ID != e.change.ID {
		return i18n.Err("assistant-mcp_sources.invalid")
	}
	if err := e.next.check(d.deps.Connector); err != nil {
		return err
	}
	if e.next.MachineID != "" {
		e.next.MachineID = d.deps.Canonical(e.next.MachineID)
	}
	for i := range e.next.Machines {
		e.next.Machines[i] = d.deps.Canonical(e.next.Machines[i])
	}
	e.next.Machines = sorted(e.next.Machines)
	for _, def := range e.next.targets() {
		if def.MachineID != "" {
			if err := d.nodeTarget(ctx, def); err != nil {
				return err
			}
		}
		if def.Transport == script {
			info, err := d.inspectScript(ctx, def)
			if err != nil {
				return err
			}
			if e.preview != "" && (e.next.ScriptSHA256 != info.SHA256 || e.next.Script != info.Path) {
				return i18n.Err("assistant-mcp_sources.script_modified")
			}
			e.next.Script, e.next.ScriptSHA256, e.preview = info.Path, info.SHA256, info.Preview
		}
	}
	e.change.Body = jsonString(e.next)
	if len(e.change.Body) > managerstore.MaxBrickBody {
		return managerstore.ErrBrickTooLarge
	}
	return nil
}

func (d *Domain) effects(ctx context.Context, rows []managerstore.ExtensionBrick, changes []managerstore.SourceChange, candidates []Candidate) (RoleChanges, error) {
	before, err := toolCatalog(rows)
	if err != nil {
		return RoleChanges{}, err
	}
	afterRows := slices.Clone(rows)
	for _, c := range changes {
		row := managerstore.ExtensionBrick{ID: c.ID, Body: c.Body, ToolCatalog: c.Catalog, Revision: c.Revision + 1,
			Digest: managerstore.BrickDigest(c.Body), ApprovedDigest: managerstore.BrickDigest(c.Body)}
		pos := slices.IndexFunc(afterRows, func(b managerstore.ExtensionBrick) bool { return b.ID == c.ID })
		if pos >= 0 {
			afterRows[pos] = row
		} else {
			afterRows = append(afterRows, row)
		}
	}
	slices.SortFunc(afterRows, func(a, b managerstore.ExtensionBrick) int { return strings.Compare(a.ID, b.ID) })
	after, err := toolCatalog(afterRows)
	if err != nil {
		return RoleChanges{}, err
	}
	return d.deps.Effects(ctx, before, after, candidates)
}

func targetFor(id string, rev int64, def definition) target {
	t := target{ID: id, Revision: rev}
	if def.ID != "" {
		t.Source = &def
	}
	return t
}

func (d *Domain) targets(a settingsArgs, rows []managerstore.ExtensionBrick, check *importCheck) ([]target, error) {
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
	if a.Action == "import" && (len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null"))) {
		f, err := os.Open(filepath.Join(d.deps.Home, "mcp.json"))
		if err != nil {
			return nil, err
		}
		defer f.Close()
		raw, err = io.ReadAll(io.LimitReader(f, maxSources*managerstore.MaxBrickBody+1))
		if err != nil {
			return nil, err
		}
	}
	if len(raw) > maxSources*managerstore.MaxBrickBody {
		if a.Action == "import" {
			check.fault("$", managerstore.ErrBrickTooLarge)
			return nil, check
		}
		return nil, managerstore.ErrBrickTooLarge
	}
	if a.Action == "import" && hasStandardServers(raw) {
		return check.standardTargets(raw), nil
	}
	var doc document
	if a.Action != "add" && decode(raw, &doc) == nil && doc.Version == 1 && doc.Sources != nil {
		seen := map[string]bool{}
		targets := make([]target, 0, len(doc.Sources))
		for i, src := range doc.Sources {
			t := target{ID: src.ID, Source: &src}
			if a.Action == "import" || a.bundle {
				t.path = fmt.Sprintf("$.sources[%d]", i)
			}
			targets = append(targets, t)
			seen[src.ID] = true
		}
		if a.Action == "set" {
			for _, b := range rows {
				if !seen[b.ID] && (b.Body != "" || b.PendingDigest != "") {
					def, err := sourceFrom(b)
					if err != nil {
						return nil, err
					}
					if def.isAndroid() {
						continue
					}
					targets = append(targets, target{ID: b.ID})
				}
			}
		}
		if a.Action == "import" || a.bundle {
			if len(targets) > maxSources {
				check.fault("$.sources", managerstore.ErrBrickLimit)
				return nil, check
			}
			return targets, nil
		}
		return checkTargets(targets)
	}
	var src definition
	if a.Action == "import" {
		check.fault("$", i18n.Err("assistant-mcp_sources.invalid"))
		return nil, check
	}
	if err := decode(raw, &src); err != nil {
		return nil, err
	}
	t := target{ID: src.ID, Source: &src, rotateSecrets: a.Action == "set"}
	if a.bundle && a.Action == "set" {
		t.path = "$"
	}
	return checkTargets([]target{t})
}

func checkTargets(targets []target) ([]target, error) {
	if len(targets) > maxSources {
		return nil, managerstore.ErrBrickLimit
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

func approvalReasons(e edit) []string {
	before, after := e.old, e.next
	if after.ID == "" {
		return nil
	}
	var reasons []string
	if before.ID == "" || after.Transport != before.Transport {
		reasons = append(reasons, "transport")
	}
	if !slices.Equal(before.Command, after.Command) || !maps.Equal(before.Env, after.Env) ||
		before.Script != after.Script || before.ScriptSHA256 != after.ScriptSHA256 || !slices.Equal(before.Args, after.Args) {
		reasons = append(reasons, "command")
	}
	if before.MachineScope != after.MachineScope || !slices.Equal(before.placement().IDs(), after.placement().IDs()) {
		reasons = append(reasons, "machine_id")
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
		!maps.Equal(before.SecretRefs, after.SecretRefs) ||
		len(after.SecretEnv)+len(after.SecretHeaders)+len(after.SecretRefs) > 0 && !e.reusesSecrets() {
		reasons = append(reasons, "secret_grant")
	}
	if after.WorkComputers && !before.WorkComputers {
		reasons = append(reasons, "work_computers")
	}
	return reasons
}

func (e edit) secretFields() (fields []proto.Field, kept []string) {
	var oldEnv, oldHeaders []string
	if e.reusesSecrets() {
		oldEnv, oldHeaders = e.old.SecretEnv, e.old.SecretHeaders
	}
	env, keptEnv := secretFields(e.next.ID, "env", e.next.SecretEnv, oldEnv)
	headers, keptHeaders := secretFields(e.next.ID, "header", e.next.SecretHeaders, oldHeaders)
	return append(env, headers...), append(keptEnv, keptHeaders...)
}

func (d *Domain) prepare(ctx context.Context, call assistantwire.ToolCall, st Store, edits []edit, report proposal, roles RoleChanges, fields []proto.Field) (string, error) {
	id := "ix_" + d.deps.Random()
	lang := d.deps.Language(ctx)
	changes := make([]managerstore.SourceChange, 0, len(edits))
	summaries := make([]string, 0, len(edits))
	for _, e := range edits {
		changes = append(changes, e.change)
		e.machine = d.machineNames(e.next)
		summaries = append(summaries, e.summary(lang, roles, e.kept, slices.Contains(report.PendingDiscovery, e.change.ID)))
	}
	if err := st.StageExtensionSources(ctx, changes, id); err != nil {
		return "", err
	}
	discard := func(ctx context.Context, _ string) { _ = st.DiscardExtensionSources(ctx, id) }
	now := d.deps.Now().UTC()
	ix := proto.Interaction{ID: id, MachineID: call.MachineID, SessionID: call.SessionID, Kind: proto.IxPermission,
		ToolName: approvalops.LauncherTool, ToolTitle: i18n.T(lang, "assistant-mcp_sources.card_title"), Private: true,
		CreatedAt: now, ExpiresAt: now.Add(15 * time.Minute), Fields: fields, Summary: strings.Join(summaries, "\n\n")}
	pinned := struct {
		Changes          []effect        `json:"changes"`
		Roles            json.RawMessage `json:"roles,omitempty"`
		PendingDiscovery []string        `json:"pending_discovery,omitempty"`
		Digest           string          `json:"digest,omitempty"`
		importSummary
	}{Changes: report.Changes, Roles: report.Roles, PendingDiscovery: report.PendingDiscovery, importSummary: report.importSummary}
	pinned.Digest = managerstore.BrickDigest(jsonString(pinned))
	ix.ToolInput = json.RawMessage(jsonString(pinned))
	out, err := d.deps.Prepare(ctx, ix, approvalops.Operation{NativeOnly: true, Replacement: Key,
		Denied: i18n.T(lang, "assistant-mcp_sources.declined"), Unanswered: i18n.T(lang, "assistant-mcp_sources.declined"),
		Discard: discard, Apply: func(ctx context.Context, r proto.Resolution) (string, error) {
			if !r.UserAllowed() {
				return "", approvalops.ErrStale
			}
			answers := make(map[string]string, len(fields))
			for _, field := range fields {
				answers[field.Key] = r.Values[field.Key]
			}
			return d.save(ctx, call, st, edits, report, id, answers)
		},
	})
	if err != nil {
		discard(context.WithoutCancel(ctx), "")
	}
	return out.Text, err
}

func (d *Domain) machineNames(def definition) string {
	names := def.placement().IDs()
	if d.deps.MachineName != nil {
		for i, id := range names {
			names[i] = cmp.Or(d.deps.MachineName(id), id)
		}
	}
	return strings.Join(names, ", ")
}

// summary names the source, where it runs and what changes. The card collects new secrets in their own fields.
func (e edit) summary(lang i18n.Lang, roles RoleChanges, keep []string, pending bool) string {
	def := e.next
	if def.ID == "" {
		return i18n.T(lang, "assistant-mcp_sources.card_remove", i18n.Args{"id": e.change.ID})
	}
	roleList := func(ids []string) string {
		labels := make([]string, 0, len(ids))
		for _, id := range ids {
			labels = append(labels, i18n.T(lang, "assistant-tool_policy.role_"+id))
		}
		return strings.Join(labels, ", ")
	}
	values := func(m map[string]string) string {
		if len(m) == 0 {
			return i18n.T(lang, "assistant-mcp_sources.card_none")
		}
		pairs := make([]string, 0, len(m))
		for _, name := range slices.Sorted(maps.Keys(m)) {
			pairs = append(pairs, name+"="+strconv.Quote(m[name]))
		}
		return strings.Join(pairs, ", ")
	}
	lines := []string{i18n.T(lang, "assistant-mcp_sources.card_source", i18n.Args{"id": def.ID})}
	plain := i18n.T(lang, "assistant-mcp_sources.card_headers", i18n.Args{"values": values(def.Headers)})
	oldValues, newValues := e.old.Headers, def.Headers
	if def.Transport != streamableHTTP {
		argv := def.Command
		if def.Transport == script {
			lines = append(lines, i18n.T(lang, "assistant-mcp_sources.card_script", i18n.Args{"path": def.Script, "digest": def.ScriptSHA256}),
				"    "+strings.ReplaceAll(e.preview, "\n", "\n    "))
			argv = def.Args
		}
		if len(argv) > 0 {
			quoted := make([]string, 0, len(argv))
			for _, arg := range argv {
				quoted = append(quoted, strconv.Quote(arg))
			}
			lines = append(lines, i18n.T(lang, "assistant-mcp_sources.card_command", i18n.Args{"command": strings.Join(quoted, " ")}))
		}
		if len(def.AllowedHosts) > 0 {
			lines = append(lines, i18n.T(lang, "assistant-mcp_sources.card_hosts", i18n.Args{"hosts": strings.Join(def.AllowedHosts, ", ")}))
		}
		plain = i18n.T(lang, "assistant-mcp_sources.card_env", i18n.Args{"values": values(def.Env)})
		oldValues, newValues = e.old.Env, def.Env
	} else {
		// The URL names the one host an HTTP source reaches.
		lines = append(lines, i18n.T(lang, "assistant-mcp_sources.card_url", i18n.Args{"url": def.URL}))
	}
	changed := e.old.Transport == def.Transport && !maps.Equal(oldValues, newValues)
	if len(newValues) > 0 || changed {
		lines = append(lines, plain)
	}
	if changed {
		lines = append(lines, i18n.T(lang, "assistant-mcp_sources.card_previous_values", i18n.Args{"values": values(oldValues)}))
	}
	if len(keep) > 0 {
		lines = append(lines, i18n.T(lang, "assistant-mcp_sources.card_keep", i18n.Args{"keep": strings.Join(keep, ", ")}))
	}
	for _, name := range slices.Sorted(maps.Keys(def.SecretRefs)) {
		lines = append(lines, name+" → "+def.SecretRefs[name])
	}
	if len(def.ReadOnlyTools) > 0 {
		lines = append(lines, i18n.T(lang, "assistant-mcp_sources.card_read_only", i18n.Args{"read_only": strings.Join(def.ReadOnlyTools, ", ")}))
	}
	if def.WorkComputers {
		lines = append(lines, i18n.T(lang, "assistant-mcp_sources.card_work_computers"))
	}
	if e.machine != "" {
		lines = append(lines, i18n.T(lang, "assistant-mcp_sources.card_machine", i18n.Args{"machine": e.machine}))
	}
	if ids := roles.Added[def.ID]; len(ids) > 0 {
		lines = append(lines, i18n.T(lang, "assistant-mcp_sources.card_roles", i18n.Args{"roles": roleList(ids)}))
	}
	if ids := roles.OnDiscovery[def.ID]; pending && len(ids) > 0 {
		lines = append(lines, i18n.T(lang, "assistant-mcp_sources.card_discover", i18n.Args{"roles": roleList(ids)}))
	}
	return strings.Join(lines, "\n")
}

func fieldKey(id, kind, name string) string { return id + "." + kind + "." + name }

func secretFields(id, kind string, names, old []string) (fields []proto.Field, kept []string) {
	for _, name := range names {
		label := id + " · " + name
		if slices.Contains(old, name) {
			kept = append(kept, label)
		} else {
			fields = append(fields, proto.Field{Key: fieldKey(id, kind, name), Label: label, Secret: true})
		}
	}
	return fields, kept
}

func (d *Domain) save(ctx context.Context, call assistantwire.ToolCall, st Store, edits []edit, report proposal, card string, answers map[string]string) (string, error) {
	rows, err := st.ExtensionBricks(ctx, managerstore.BrickSource)
	if err != nil {
		return "", err
	}
	byID := make(map[string]managerstore.ExtensionBrick, len(rows))
	for _, b := range rows {
		byID[b.ID] = b
	}
	for _, e := range edits {
		change := e.change
		row := byID[change.ID]
		if row.Revision != change.Revision || card != "" && (row.PendingCardID != card || row.PendingDigest != managerstore.BrickDigest(change.Body) || row.PendingBody != change.Body) {
			return "", approvalops.ErrStale
		}
	}
	changes := make([]managerstore.SourceChange, 0, len(edits))
	planning := d.deps.Planning != nil && d.deps.Planning(ctx)
	for _, e := range edits {
		change := e.change
		if e.next.ID != "" {
			b := byID[change.ID]
			if !b.Approved() {
				b.ToolCatalog = ""
			}
			if !b.Approved() || !e.reusesSecrets() {
				b.SealedEnv, b.SealedHeaders = "", ""
			}
			change.Catalog = b.ToolCatalog
			var err error
			envRefs, headerRefs := e.next.references()
			change.SealedEnv, err = d.seal(e.next.SecretEnv, envRefs, e.next.ID, "env", b.SealedEnv, answers)
			if err != nil {
				return "", err
			}
			change.SealedHeaders, err = d.seal(e.next.SecretHeaders, headerRefs, e.next.ID, "header", b.SealedHeaders, answers)
			if err != nil {
				return "", err
			}
			if !planning && slices.Contains(report.PendingDiscovery, change.ID) {
				b.SealedEnv, b.SealedHeaders = change.SealedEnv, change.SealedHeaders
				tools, err := d.discoverTargets(ctx, e.next, b)
				if err != nil {
					return "", err
				}
				change.Catalog = jsonString(tools)
				readOnly := []string{}
				for _, tool := range tools {
					if slices.Contains(e.next.ReadOnlyTools, tool.Raw) {
						readOnly = append(readOnly, tool.Raw)
					}
				}
				report.Discovered = append(report.Discovered, sourceDiscovery{describeDiscovery(e.next.ID, tools),
					d.machineNames(e.next), readOnly, len(tools) - len(readOnly)})
			}
		}
		changes = append(changes, change)
	}
	roles, err := d.effects(ctx, rows, changes, nil)
	if err != nil {
		return "", err
	}
	report.Roles = roles.Diff
	// Check the same authority again after discovery, before the source or its bundle commits.
	if !planning && card == "" && approvalops.Settings(ctx) == approvalops.Direct {
		if !d.deps.StillDirect(ctx, call) {
			return "", approvalops.ErrStale
		}
		for i := range changes {
			changes[i].Direct = true
		}
	} else if !planning && edits[0].change.Direct {
		if !d.ownerOnboardingTurn(ctx, call) {
			return "", approvalops.ErrStale
		}
		if ok, err := d.safeLocalOnboarding(ctx, edits); err != nil {
			return "", err
		} else if !ok {
			return "", approvalops.ErrStale
		}
	}
	if err := st.SaveExtensionSources(ctx, changes, card); err != nil {
		if errors.Is(err, managerstore.ErrBrickChanged) {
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

func (d *Domain) discoverTargets(ctx context.Context, def definition, b managerstore.ExtensionBrick) ([]declaredTool, error) {
	deadline, cancel := context.WithTimeout(ctx, time.Duration(def.TimeoutSec)*time.Second)
	defer cancel()
	var tools []declaredTool
	for i, target := range def.targets() {
		conn, err := d.connect(deadline, target, b)
		if err != nil {
			return nil, err
		}
		listed := *conn.catalog.Load()
		_ = conn.client.Close()
		if i == 0 {
			tools = listed
		} else {
			tools = slices.DeleteFunc(tools, func(tool declaredTool) bool {
				return !slices.ContainsFunc(listed, func(other declaredTool) bool {
					return tool.Raw == other.Raw && bytes.Equal(tool.InputSchema, other.InputSchema)
				})
			})
		}
	}
	return tools, nil
}

func (d *Domain) export(rows []managerstore.ExtensionBrick, dryRun bool) (string, error) {
	doc := document{Version: 1, Sources: []definition{}}
	for _, b := range rows {
		if b.Approved() {
			def, err := sourceFrom(b)
			if err != nil {
				return "", err
			}
			if !def.isAndroid() {
				doc.Sources = append(doc.Sources, def)
			}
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
