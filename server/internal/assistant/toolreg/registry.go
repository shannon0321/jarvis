// Package toolreg resolves tool declarations and calls against the same role policy.
package toolreg

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type ToolManifest struct {
	Name            string   `json:"name"`
	Domain          string   `json:"domain"`
	SchemaName      string   `json:"schema_name,omitempty"`
	CapabilitiesTag []string `json:"capabilities_tag,omitempty"`
	TargetChannel   string   `json:"target_channel,omitempty"`
	CoreRankHint    int      `json:"core_rank_hint,omitempty"`
	WorkGuide       bool     `json:"work_guide,omitempty"`
	AllowWorkNode   bool     `json:"allow_work_node,omitempty"`
	MutatesExternal bool     `json:"mutates_external,omitempty"`
}

type CallContext struct {
	MachineID, SessionID, Role, SpaceID string
	Assistant                           bool
}

type ToolProvider interface {
	Manifests() []ToolManifest
	Invoke(context.Context, CallContext, string, json.RawMessage) (proto.ToolResult, error)
}

type Handler func(context.Context, CallContext, string, json.RawMessage) (proto.ToolResult, error)

type Policy interface {
	Order() []string
	Select(name string, tags []string, workNode bool) (template string, schema json.RawMessage, allowed bool)
}

type Entry struct {
	ToolManifest
	provider ToolProvider
	tool     proto.Tool
}

func (e Entry) Invoke(ctx context.Context, call CallContext, args json.RawMessage) (proto.ToolResult, error) {
	if len(args) == 0 {
		args = json.RawMessage("{}")
	}
	return e.provider.Invoke(ctx, call, e.Name, args)
}

type Registry struct {
	entries []Entry
	byName  map[string]Entry
}

func New(providers ...ToolProvider) Registry {
	r := Registry{byName: make(map[string]Entry)}
	for _, provider := range providers {
		for _, m := range provider.Manifests() {
			entry := Entry{ToolManifest: m, provider: provider}
			if p, ok := provider.(interface{ declaration(string) proto.Tool }); ok {
				entry.tool = p.declaration(m.Name)
			}
			r.entries = append(r.entries, entry)
			r.byName[m.Name] = entry
		}
	}
	return r
}

// Builtin returns the manager-owned definition for trusted internal calls.
func (r Registry) Builtin(name string) (Entry, bool) {
	e, ok := r.byName[name]
	return e, ok && e.Domain != "extension"
}

type Session struct {
	Policy        Policy
	WorkNode      bool
	Knowledge     bool
	ExtensionTags []string
}

func (s Session) permits(e Entry) (string, json.RawMessage, bool) {
	if s.WorkNode && !e.AllowWorkNode || e.Domain == "knowledge" && !s.Knowledge {
		return "", nil, false
	}
	return s.Policy.Select(e.Name, e.CapabilitiesTag, s.WorkNode)
}

func (r Registry) Resolve(session Session, name string) (Entry, bool) {
	e, exists := r.byName[name]
	if !exists {
		return Entry{}, false
	}
	_, _, allowed := session.permits(e)
	return e, allowed
}

func (r Registry) Catalog(session Session, enabled func(ToolManifest) bool) []proto.Tool {
	entries := r.entries
	if order := session.Policy.Order(); len(order) > 0 {
		entries = slices.Clone(entries)
		slices.SortStableFunc(entries, func(a, b Entry) int {
			return slices.Index(order, a.Name) - slices.Index(order, b.Name)
		})
	}
	tools := make([]proto.Tool, 0, len(entries))
	for _, e := range entries {
		template, override, ok := session.permits(e)
		if !ok || enabled != nil && !enabled(e.ToolManifest) {
			continue
		}
		if e.Domain == "extension" {
			t := e.tool
			if len(override) > 0 {
				t.InputSchema = slices.Clone(override)
			}
			tools = append(tools, t)
		} else if e.SchemaName != "" {
			tools = append(tools, declaration(e.ToolManifest, template, override))
		}
	}
	return tools
}

func declaration(m ToolManifest, template string, override json.RawMessage) proto.Tool {
	if template == "" {
		template = m.SchemaName
	}
	spec := prompts.Tool(template)
	if len(override) > 0 {
		spec.InputSchema = slices.Clone(override)
	}
	return proto.Tool{Name: m.Name, Description: spec.Description, InputSchema: spec.InputSchema}
}

type provider struct {
	manifests []ToolManifest
	tools     map[string]proto.Tool
	invoke    Handler
}

func (p provider) Manifests() []ToolManifest          { return p.manifests }
func (p provider) declaration(name string) proto.Tool { return p.tools[name] }
func (p provider) Invoke(ctx context.Context, c CallContext, name string, args json.RawMessage) (proto.ToolResult, error) {
	if p.invoke == nil {
		return proto.ToolResult{}, errors.New("tool provider unavailable")
	}
	return p.invoke(ctx, c, name, args)
}

// Extensions adapts an active extension catalog without rewriting its declarations.
func Extensions(tools []proto.Tool, tag string, invoke Handler) ToolProvider {
	p := provider{tools: make(map[string]proto.Tool), invoke: invoke}
	for _, t := range tools {
		m := extensionManifest(t.Name)
		m.CapabilitiesTag = []string{tag, "extension:guest"}
		p.manifests = append(p.manifests, m)
		p.tools[t.Name] = t
	}
	return p
}

func extensionManifest(name string) ToolManifest {
	return ToolManifest{Name: name, Domain: "extension", MutatesExternal: true}
}

// ErrNotOffered lets a dynamic provider report that it does not own the name.
var ErrNotOffered = errors.New("tool not offered")

func Unknown(name string) error { return fmt.Errorf("unknown tool %s", name) }

// Invoke uses the same profile selection as Catalog. Dynamic extensions can resolve
// a call against their live tool registry, without first fetching their declarations.
func (r Registry) Invoke(ctx context.Context, session Session, call CallContext, name string, args json.RawMessage, extension, assistant Handler) (proto.ToolResult, error) {
	entry, allowed := r.Resolve(session, name)
	reserved := entry.Domain == "knowledge" || name == "persona_settings" || entry.Domain == "a2a" || entry.Domain == "secrets"
	if !reserved && extension != nil && len(session.ExtensionTags) > 0 {
		m := extensionManifest(name)
		m.CapabilitiesTag = session.ExtensionTags
		if _, _, ok := session.permits(Entry{ToolManifest: m}); ok {
			result, err := extension(ctx, call, name, args)
			if !errors.Is(err, ErrNotOffered) {
				return result, err
			}
		}
	}
	if !allowed {
		return proto.ToolResult{}, Unknown(name)
	}
	if assistant != nil && entry.Domain != "extension" && slices.Contains(entry.CapabilitiesTag, "assistant") {
		return assistant(ctx, call, name, args)
	}
	return entry.Invoke(ctx, call, args)
}

// Named is the fixed declaration set also used by legacy runtime registration.
func Named(names []string) []proto.Tool {
	tools := make([]proto.Tool, 0, len(names))
	for _, name := range names {
		tools = append(tools, declaration(ToolManifest{Name: name, SchemaName: name}, "", nil))
	}
	return tools
}
func Result(res proto.ToolResult, err error) proto.ToolResult {
	if err != nil {
		res.Content = []proto.Content{{Type: "text", Text: apierr.English(err)}}
		res.IsError = true
	}
	return res
}

// WorkResult carries dispatch evidence separately from the tool's prose.
func WorkResult(text string, receipt proto.WorkReceipt, err error) (proto.ToolResult, error) {
	res := proto.TextResult(text, false)
	if receipt.V != 0 {
		var encodeErr error
		res.StructuredContent, encodeErr = json.Marshal(struct {
			Receipt proto.WorkReceipt `json:"persona_work_receipt"`
		}{receipt})
		if encodeErr != nil {
			return res, errors.Join(err, encodeErr)
		}
	}
	return res, err
}
