package mcpsources

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/pasteparse"
)

type importCheck struct {
	issues, notices []assistantwire.ValidationIssue
}

type importSummary struct {
	Validation *assistantwire.ValidationReport `json:"validation,omitempty"`
	Notices    []assistantwire.ValidationIssue `json:"notices,omitempty"`
}

func (c *importCheck) summary() importSummary {
	report := assistantwire.NewValidationReport(Key, c.issues)
	return importSummary{Validation: &report, Notices: c.notices}
}

func (c *importCheck) Error() string { return c.issues[0].Issue }

func (c *importCheck) ValidationIssues() []assistantwire.ValidationIssue { return c.issues }

func (c *importCheck) fault(path string, err error) {
	if len(c.issues) < assistantwire.MaxValidationIssues {
		c.issues = append(c.issues, assistantwire.ValidationIssue{Path: path, Issue: i18n.English(err)})
	}
}

type standardDocument struct {
	Servers map[string]json.RawMessage `json:"mcpServers"`
}

type standardServer struct {
	Command string            `json:"command"`
	Args    []string          `json:"args"`
	Env     map[string]string `json:"env"`
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers"`
}

func hasStandardServers(raw json.RawMessage) bool {
	var doc struct {
		Servers json.RawMessage `json:"mcpServers"`
	}
	return json.Unmarshal(raw, &doc) == nil && doc.Servers != nil
}

func importID(name string) string {
	id := normalizedTool.ReplaceAllString(strings.ToLower(name), "")
	if id != "" && id[0] >= '0' && id[0] <= '9' {
		id = "m" + id
	}
	return id[:min(len(id), 16)]
}

func (c *importCheck) standardTargets(raw json.RawMessage) []target {
	var doc standardDocument
	if err := decode(raw, &doc); err != nil || doc.Servers == nil {
		c.fault("$.mcpServers", i18n.Err("assistant-mcp_sources.invalid"))
		return nil
	}
	if len(doc.Servers) > maxSources {
		c.fault("$.mcpServers", managerstore.ErrBrickLimit)
		return nil
	}
	targets := make([]target, 0, len(doc.Servers))
	for i, name := range slices.Sorted(maps.Keys(doc.Servers)) {
		// A submitted name can itself contain a credential. Refer to the entry by sorted position.
		path := fmt.Sprintf("$.mcpServers[%d]", i)
		if pasteparse.SecretValue(name) {
			c.fault(path, i18n.Err("assistant-mcp_sources.source_id"))
			continue
		}
		var entry *standardServer
		if err := decode(doc.Servers[name], &entry); err != nil || entry == nil {
			c.fault(path, i18n.Err("assistant-mcp_sources.invalid"))
			continue
		}
		src := definition{ID: importID(name), URL: entry.URL, Env: entry.Env, Headers: entry.Headers, ReadOnlyTools: []string{}}
		if src.URL != "" && entry.Command == "" && len(entry.Args) == 0 {
			src.Transport = streamableHTTP
		} else {
			src.Transport, src.Command = stdio, append([]string{entry.Command}, entry.Args...)
		}
		targets = append(targets, target{ID: src.ID, Source: &src, path: path})
	}
	return targets
}

func (c *importCheck) strip(path string, src *definition) bool {
	var env, headers bool
	src.SecretEnv, env = c.stripFields(path+".env", src.Env, src.SecretEnv, pasteparse.SecretEnv)
	src.SecretHeaders, headers = c.stripFields(path+".headers", src.Headers, src.SecretHeaders, pasteparse.SecretHeader)
	return env || headers
}

func (c *importCheck) stripFields(path string, fields map[string]string, secrets []string, isSecret func(string, string) bool) ([]string, bool) {
	if slices.ContainsFunc(secrets, pasteparse.SecretValue) {
		c.fault(path, i18n.Err("assistant-mcp_sources.secret_args"))
	}
	stripped := false
	for _, name := range slices.Sorted(maps.Keys(fields)) {
		if pasteparse.SecretValue(name) {
			c.fault(path, i18n.Err("assistant-mcp_sources.secret_args"))
			continue
		}
		value := fields[name]
		if !isSecret(name, value) && !strings.Contains(value, "op://") {
			continue
		}
		delete(fields, name)
		stripped = true
		if !slices.Contains(secrets, name) {
			secrets = append(secrets, name)
		}
		if len(c.notices) < assistantwire.MaxValidationIssues {
			c.notices = append(c.notices, assistantwire.ValidationIssue{Path: path + "[" + fmt.Sprintf("%q", name) + "]",
				Issue: "secret field moved to owner approval; plaintext stripped"})
		}
	}
	return secrets, stripped
}

// PreviewImport uses the same planner as the settings import with an explicit pasted value.
func (d *Domain) PreviewImport(ctx context.Context, value json.RawMessage) (json.RawMessage, error) {
	if len(value) == 0 || bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
		check := &importCheck{}
		check.fault("$", i18n.Err("assistant-mcp_sources.invalid"))
		return nil, check
	}
	return d.changeDocument(ctx, assistantwire.ToolCall{}, settingsArgs{Action: "import", Value: value, DryRun: true})
}

// BundleChange is the source part of the bundle planner, whose caller owns the bundle's authorization and transaction.
func (d *Domain) BundleChange(ctx context.Context, call assistantwire.ToolCall, action string, value json.RawMessage, dryRun bool) (json.RawMessage, error) {
	if action == "set" && hasStandardServers(value) {
		action = "import"
	}
	return d.changeDocument(ctx, call, settingsArgs{Action: action, Value: value, DryRun: dryRun, bundle: true})
}

func (d *Domain) changeDocument(ctx context.Context, call assistantwire.ToolCall, args settingsArgs) (json.RawMessage, error) {
	st := d.deps.Store()
	if st == nil {
		return nil, i18n.Err("assistant-mcp_sources.store")
	}
	rows, err := st.ExtensionBricks(ctx, managerstore.BrickSource)
	if err != nil {
		return nil, err
	}
	out, err := d.edit(ctx, call, st, rows, args, &importCheck{})
	return json.RawMessage(out), err
}
