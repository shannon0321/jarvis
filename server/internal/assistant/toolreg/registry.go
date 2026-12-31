// Package toolreg resolves tool declarations and calls against the same role policy.
package toolreg

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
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
	SourceID        string   `json:"source_id,omitempty"`
	AllowedMachines []string `json:"allowed_machines,omitempty"`
	AllowWorkNode   bool     `json:"allow_work_node,omitempty"`
	MutatesExternal bool     `json:"mutates_external,omitempty"`
}

type CallContext struct {
	InboxRef                            string // manager-bound, scoped to deliveries to this worker
	MachineID, SessionID, Role, SpaceID string
	TargetMachine                       string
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
		if _, builtin := provider.(builtinProvider); builtin {
			r.register(provider)
		}
	}
	for _, provider := range providers {
		if _, builtin := provider.(builtinProvider); !builtin {
			r.register(provider)
		}
	}
	return r
}

func (r *Registry) register(provider ToolProvider) {
	for _, m := range provider.Manifests() {
		if _, exists := r.byName[m.Name]; exists {
			slog.Warn("skipping duplicate tool declaration", "tool", m.Name, "domain", m.Domain)
			continue
		}
		entry := Entry{ToolManifest: m, provider: provider}
		if p, ok := provider.(interface{ declaration(string) proto.Tool }); ok {
			entry.tool = p.declaration(m.Name)
		}
		r.entries = append(r.entries, entry)
		r.byName[m.Name] = entry
	}
}

// Builtin returns the manager-owned definition for trusted internal calls.
func (r Registry) Builtin(name string) (Entry, bool) {
	e, ok := r.byName[name]
	return e, ok && e.tool.Name == ""
}

type Session struct {
	Policy        Policy
	MachineID     string
	RemoteSources map[string]string
	WorkNode      bool
	Knowledge     bool
	ExtensionTags []string
}

// Labels are the manifest's tags and what else the owner's tool policy selects it by: tag:<domain>, and tag:read or
// tag:write by whether it changes something.
func (m ToolManifest) Labels() []string {
	effect := "tag:read"
	if m.MutatesExternal {
		effect = "tag:write"
	}
	return append(slices.Clone(m.CapabilitiesTag), "tag:"+m.Domain, effect)
}

// Target resolves a scoped source's routing grant using only the authenticated session.
func (s Session) Target(m ToolManifest) (string, bool) {
	if m.AllowedMachines == nil {
		return "", s.RemoteSources[m.SourceID] == ""
	}
	target := s.RemoteSources[m.SourceID]
	if target == "" {
		target = s.MachineID
	}
	return target, target != "" && slices.Contains(m.AllowedMachines, target)
}

func (s Session) ceiling(e Entry) bool {
	if s.WorkNode && !e.AllowWorkNode || e.Domain == "knowledge" && !s.Knowledge {
		return false
	}
	_, allowed := s.Target(e.ToolManifest)
	return allowed
}

func (s Session) permits(e Entry) (string, json.RawMessage, bool) {
	if !s.ceiling(e) {
		return "", nil, false
	}
	return s.Policy.Select(e.Name, e.Labels(), s.WorkNode)
}

// disabled: the owner's tool policy, and nothing else, keeps e from the session.
func (s Session) disabled(e Entry) bool {
	p, ok := s.Policy.(interface {
		Disabled(name string, tags []string, workNode bool) bool
	})
	return ok && s.ceiling(e) && p.Disabled(e.Name, e.Labels(), s.WorkNode)
}

// DisabledNames are the listed tools the owner's tool policy keeps from the session.
func (r Registry) DisabledNames(session Session) []string {
	var names []string
	for _, e := range r.entries {
		if session.disabled(e) {
			names = append(names, e.Name)
		}
	}
	return names
}

// Tags are what a policy selects name by: its entry's labels, else those of a live extension tool no list carried.
func (r Registry) Tags(name string) []string {
	if e, ok := r.byName[name]; ok {
		return e.Labels()
	}
	return extensionManifest(name).Labels()
}

// Lists says whether name is a tool of the registry's.
func (r Registry) Lists(name string) bool {
	_, ok := r.byName[name]
	return ok
}

// Names are the tools that can be listed: every entry with a declaration.
func (r Registry) Names() []string {
	names := make([]string, 0, len(r.entries))
	for _, e := range r.entries {
		if e.SchemaName != "" || e.tool.Name != "" {
			names = append(names, e.Name)
		}
	}
	return names
}

// Tagged says whether a tag: selector for tag would match any listed tool.
func (r Registry) Tagged(tag string) bool {
	return slices.ContainsFunc(r.entries, func(e Entry) bool {
		labels := e.Labels()
		return slices.Contains(labels, tag) || slices.Contains(labels, "tag:"+tag)
	})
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
		if e.tool.Name != "" {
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
	manifests := make([]ToolManifest, 0, len(tools))
	for _, t := range tools {
		m := extensionManifest(t.Name)
		m.CapabilitiesTag = []string{tag, "extension:guest"}
		manifests = append(manifests, m)
	}
	return Dynamic(manifests, tools, invoke)
}

// Dynamic adapts declarations supplied by a provider at runtime.
func Dynamic(manifests []ToolManifest, tools []proto.Tool, invoke Handler) ToolProvider {
	p := provider{manifests: manifests, tools: make(map[string]proto.Tool, len(tools)), invoke: invoke}
	for _, t := range tools {
		if _, exists := p.tools[t.Name]; !exists {
			p.tools[t.Name] = t
		}
	}
	return p
}

func extensionManifest(name string) ToolManifest {
	return ToolManifest{Name: name, Domain: "extension", MutatesExternal: true}
}

// ErrNotOffered lets a dynamic provider report that it does not own the name.
var ErrNotOffered = errors.New("tool not offered")

func Unknown(name string) error { return fmt.Errorf("unknown tool %s", name) }

// Disabled is the refusal of a tool the owner's tool policy keeps from the caller.
func Disabled(name string) error {
	return fmt.Errorf("%s is disabled by the owner's tool policy", name)
}

// OwnerDisabled: the owner's tool policy, and nothing else, keeps name from the session.
func (r Registry) OwnerDisabled(session Session, name string) bool {
	e, ok := r.byName[name]
	return ok && session.disabled(e)
}

// Refusal is why session may not call name: the owner's tool policy, or there is no such tool for it.
func (r Registry) Refusal(session Session, name string) error {
	if r.OwnerDisabled(session, name) {
		return Disabled(name)
	}
	return Unknown(name)
}

// live is the manifest Invoke hands the extensions' live dispatch name with: the list's when it carries it, else the
// session's extension tags. ok says session may call it there; some names never go.
func (r Registry) live(session Session, name string) (m ToolManifest, ok bool) {
	entry := r.byName[name]
	if entry.Domain == "mcp" || entry.Domain == "knowledge" || name == "persona_settings" || entry.Domain == "a2a" ||
		entry.Domain == "secrets" || len(session.ExtensionTags) == 0 {
		return ToolManifest{}, false
	}
	m = extensionManifest(name)
	m.CapabilitiesTag = session.ExtensionTags
	if entry.Domain == "extension" {
		m = entry.ToolManifest // the list's own labels
	}
	_, _, ok = session.permits(Entry{ToolManifest: m})
	return m, ok
}

// Unlisted is what Invoke does with name, a tool no list carries, on the extensions' live dispatch: the tags the
// owner's tool policy selects it by there, whether session may call it, and whether only that policy keeps it from it.
func (r Registry) Unlisted(session Session, name string) (tags []string, callable, disabled bool) {
	if r.Lists(name) || len(session.ExtensionTags) == 0 {
		return nil, false, false
	}
	m, callable := r.live(session, name)
	return m.Labels(), callable, !callable && session.disabled(Entry{ToolManifest: m})
}

// Invoke uses the same profile selection as Catalog. Dynamic extensions can resolve
// a call against their live tool registry, without first fetching their declarations.
func (r Registry) Invoke(ctx context.Context, session Session, call CallContext, name string, args json.RawMessage, extension, assistant Handler) (proto.ToolResult, error) {
	entry, allowed := r.Resolve(session, name)
	if extension != nil && (!allowed || entry.Domain == "extension") {
		if _, ok := r.live(session, name); ok {
			result, err := extension(ctx, call, name, args)
			if !errors.Is(err, ErrNotOffered) {
				return result, err
			}
		}
	}
	if !allowed {
		return proto.ToolResult{}, r.Refusal(session, name)
	}
	if assistant != nil && entry.Domain != "extension" && slices.Contains(entry.CapabilitiesTag, "assistant") {
		return assistant(ctx, call, name, args)
	}
	call.TargetMachine, _ = session.Target(entry.ToolManifest)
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
