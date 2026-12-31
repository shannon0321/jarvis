package settings

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/approval"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/readview"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

type Query struct {
	readview.Window
	Prefix string `json:"prefix"`
}

func (q Query) Active() bool { return q.Prefix != "" || q.Window.Active() }

// Entry supplies the behavior registered for a setting by its owner.
type Entry struct {
	assistantwire.Setting
	Get             func(context.Context) (string, error)
	DescribeCurrent func(context.Context) (string, error) // supplies the full value for describe
	Details         func(context.Context) any
	Prepare         func(context.Context, string, json.RawMessage) (*Change, error)
	Title           func(i18n.Lang) string
	NoCurrent       bool
	Meta            Meta
}

type Change struct {
	RequiresApproval bool
	Summary          string
	Card             func(i18n.Lang) string
	Apply            func(context.Context) (string, error)
}

type Hub interface {
	List(context.Context) ([]assistantwire.Setting, error)
	Tool(context.Context, assistantwire.ToolCall, json.RawMessage) proto.ToolResult
}

type Connections interface {
	Key() string
	Manage(context.Context, string, string, json.RawMessage) proto.ToolResult
	ListHint(context.Context, assistantwire.ToolCall, json.RawMessage) string
}

// Owner is a key its own domain handles whole: every action of it, its dry run and its revert_token.
type Owner interface {
	Key() string
	Setting() assistantwire.Setting
	Owns(revertToken json.RawMessage) bool
	Tool(context.Context, assistantwire.ToolCall, json.RawMessage) proto.ToolResult
}

type Registry interface {
	Entries() []Entry
}

type Directory interface {
	Render(context.Context, assistantwire.ToolCall, Query, []assistantwire.Setting, time.Time) (string, error)
}

type Dependencies[P any] struct {
	Hub                Hub
	Connections        Connections
	Launchers          func(context.Context, assistantwire.ToolCall, json.RawMessage) proto.ToolResult
	Owners             []Owner
	Registry           Registry
	Directory          Directory
	Language           func(context.Context) i18n.Lang
	Now                func() time.Time
	Preferences        func() PreferenceStore[P]
	ValidatePreference func(P) error
	Logf               func(string, ...any)
}

type Domain[P any] struct {
	deps        Dependencies[P]
	preferences preferenceCache[P]
}

func New[P any](deps Dependencies[P]) *Domain[P] { return &Domain[P]{deps: deps} }

// toolArgs are persona_settings' arguments.
type toolArgs struct {
	Query
	Action string          `json:"action"`
	Key    string          `json:"key"`
	Value  json.RawMessage `json:"value"`
	ID     string          `json:"id"`
	DryRun bool            `json:"dry_run"`
}

const (
	settingsPagingFields = "cursor max_bytes prefix view"
	settingsFields       = "action dry_run id key value " + settingsPagingFields
)

func (d *Domain[P]) Tool(ctx context.Context, call assistantwire.ToolCall, args json.RawMessage) proto.ToolResult {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(args, &fields); err != nil {
		return proto.TextResult(fmt.Sprintf("invalid arguments: %v", err), true)
	}
	valid := strings.Fields(settingsFields)
	var unknown []string
	for name := range fields {
		if !slices.Contains(valid, name) {
			unknown = append(unknown, name)
		}
	}
	if len(unknown) > 0 {
		slices.Sort(unknown)
		return proto.TextResult(fmt.Sprintf("unknown persona_settings arguments %q. Use only %s.", unknown, strings.Join(valid, ", ")), true)
	}
	var a toolArgs
	if err := json.Unmarshal(args, &a); err != nil {
		return proto.TextResult(fmt.Sprintf("invalid arguments: %v", err), true)
	}
	if a.Active() && a.Action != "" && a.Action != "list" {
		return proto.TextResult("paging is available only for list", true)
	}
	for _, o := range d.deps.Owners {
		if a.Key == o.Key() || a.Key == "" && a.Action == "revert" && o.Owns(a.Value) {
			// Strict owners accept their own arguments without empty directory paging fields.
			if !a.Active() {
				n := len(fields)
				for _, name := range strings.Fields(settingsPagingFields) {
					delete(fields, name)
				}
				if len(fields) != n {
					args, _ = json.Marshal(fields)
				}
			}
			return o.Tool(ctx, call, args)
		}
	}
	if a.Action == "revert" {
		key, value, err := RevertOf(a.Value)
		if err != nil || a.Key != "" && a.Key != key {
			return proto.TextResult("revert takes the revert_token of a change as value (and its key, if any)", true)
		}
		a.Action, a.Key, a.Value = "set", key, value
	}
	if a.Key == "launchers" || a.Key == d.deps.Connections.Key() {
		if a.DryRun {
			return proto.TextResult(a.Key+" takes no dry_run: use describe and get. Wait if an owner's card appears", true)
		}
		if a.Key == "launchers" {
			return d.deps.Launchers(ctx, call, args)
		}
		return d.deps.Connections.Manage(ctx, call.MachineID, call.SessionID, args)
	}
	if a.Action == "remove" && len(a.Value) == 0 && a.ID != "" {
		a.Value, _ = json.Marshal(a.ID)
	}
	entries := d.deps.Registry.Entries()
	switch a.Action {
	case "", "list":
		text, err := d.list(ctx, call, a.Query, entries)
		if err != nil {
			return proto.TextResult(i18n.English(err), true)
		}
		if !a.Active() {
			text += d.deps.Connections.ListHint(ctx, call, args)
		}
		return proto.TextResult(text, false)
	case "describe":
		text, err := d.describe(ctx, a.Key, entries)
		if err != nil {
			return proto.TextResult(i18n.English(err), true)
		}
		return proto.TextResult(text, false)
	}
	for _, entry := range entries {
		if entry.Key == a.Key {
			text, err := d.apply(ctx, entry, a.Action, a.Value, a.DryRun)
			if err != nil {
				if refusal, ok := contextpolicy.RefusalResult(err); ok {
					return refusal
				}
				return proto.TextResult(i18n.English(err), true)
			}
			result := proto.TextResult(text, false)
			if entry.Details != nil && !a.DryRun && (a.Action == "get" || a.Action == "set") {
				result.StructuredContent, _ = json.Marshal(entry.Details(ctx))
			}
			return result
		}
	}
	if a.DryRun {
		return proto.TextResult(a.Key+" takes no dry_run: the hub or an extension owns it; describe and get show what a set would change", true)
	}
	return d.deps.Hub.Tool(ctx, call, args)
}

// list is the domain index without a prefix or window, else the paged directory of the keys under the prefix.
func (d *Domain[P]) list(ctx context.Context, call assistantwire.ToolCall, query Query, entries []Entry) (string, error) {
	all, err := d.deps.Hub.List(ctx)
	if err != nil {
		return "", err
	}
	for i := range all {
		all[i].DryRun = cmp.Or(all[i].DryRun, assistantwire.DryRunUnsupported) // a relayed set takes none here
	}
	for _, e := range entries {
		setting := e.Setting
		setting.DryRun = cmp.Or(setting.DryRun, assistantwire.DryRunSupported) // apply answers it
		all = append(all, setting)
	}
	for _, o := range d.deps.Owners {
		all = append(all, o.Setting())
	}
	return d.deps.Directory.Render(ctx, call, query, all, d.deps.Now())
}

func (d *Domain[P]) apply(ctx context.Context, entry Entry, action string, value json.RawMessage, dryRun bool) (string, error) {
	if action == "get" {
		return entry.Get(ctx)
	}
	if dryRun && action == "test" {
		return "", errors.New("test changes nothing: send it without dry_run")
	}
	var before json.RawMessage
	if entry.Meta.Raw != nil && action == "set" {
		before, _ = entry.Meta.Raw(ctx)
	}
	shownBefore := d.current(ctx, entry)
	change, err := entry.Prepare(ctx, action, value)
	if err != nil {
		return "", err
	}
	if change.Apply == nil {
		return change.Summary, nil
	}
	proposal := change.Summary
	if change.Card != nil {
		proposal = change.Card(i18n.En)
	}
	if strings.TrimSpace(proposal) == "" {
		proposal = entry.Title(i18n.En)
	}
	r := Receipt{Key: entry.Key, Before: shownBefore, Applies: entry.Meta.Applies}
	if dryRun {
		r.After, r.DryRun = textfmt.Clip(textfmt.OneLine(string(value)), receiptClip), true
		r.RequiresApproval = new(approval.Settings(ctx).RequiresApproval(change.RequiresApproval))
		return FormatResult(proposal, "Dry run: nothing was saved.") + "\n" + r.Line(), nil
	}
	applied, err := change.Apply(ctx)
	if err != nil {
		return "", err
	}
	r.After = d.current(ctx, entry)
	r.RevertToken = revertToken(entry.Key, before)
	return FormatResult(proposal, applied) + "\n" + r.Line(), nil
}

// current is the value in effect as get reads it, clipped; none for a setting whose read is slow.
func (d *Domain[P]) current(ctx context.Context, entry Entry) string {
	if entry.NoCurrent || entry.Get == nil {
		return ""
	}
	read := entry.Meta.ReceiptValue
	if read == nil {
		read = entry.Get
	}
	v, err := read(ctx)
	if err != nil {
		return ""
	}
	return textfmt.Clip(textfmt.OneLine(v), receiptClip)
}

func FormatResult(summary, applied string) string {
	summary = strings.TrimSpace(summary)
	applied = strings.TrimSpace(applied)
	switch {
	case summary == "":
		return applied
	case applied == "" || applied == summary || strings.Contains(applied, summary):
		return applied
	default:
		return summary + "\n" + applied
	}
}

const (
	receiptClip = 200
	// revertMax keeps a revert_token short enough to send back: a longer value is set again with set.
	revertMax    = 1024
	revertPrefix = "rv1."
)

// Receipt is what a change of an assistant setting answers with, after its result line.
type Receipt struct {
	Key              string `json:"key"`
	Before           string `json:"before,omitempty"`
	After            string `json:"after,omitempty"`
	Applies          string `json:"applies,omitempty"`
	RevertToken      string `json:"revert_token,omitempty"`
	DryRun           bool   `json:"dry_run,omitempty"`
	RequiresApproval *bool  `json:"requires_approval,omitempty"`
}

func (r Receipt) Line() string {
	if r.Applies == "" {
		r.Applies = "once saved"
	}
	raw, _ := json.Marshal(r)
	return "receipt: " + string(raw)
}

// revertToken names the change back to before: revert sets it again through the same checks and cards.
func revertToken(key string, before json.RawMessage) string {
	if len(before) == 0 || len(before) > revertMax {
		return ""
	}
	raw, _ := json.Marshal(struct {
		K string          `json:"k"`
		V json.RawMessage `json:"v"`
	}{key, before})
	return revertPrefix + base64.RawURLEncoding.EncodeToString(raw)
}

// RevertOf is the setting and the value a revert_token sets again.
func RevertOf(value json.RawMessage) (string, json.RawMessage, error) {
	var token string
	if err := json.Unmarshal(value, &token); err != nil || !strings.HasPrefix(token, revertPrefix) {
		return "", nil, errors.New("not a revert_token")
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(token, revertPrefix))
	if err != nil {
		return "", nil, err
	}
	var t struct {
		K string          `json:"k"`
		V json.RawMessage `json:"v"`
	}
	if err := json.Unmarshal(raw, &t); err != nil || t.K == "" || len(t.V) == 0 {
		return "", nil, errors.New("not a revert_token")
	}
	return t.K, t.V, nil
}
