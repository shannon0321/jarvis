package extmgr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/approval"
	"github.com/shannon0321/jarvis/server/internal/extwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/selfsettings"
)

// The manager's part of persona_settings (Control Persona itself): the settings of what moved here
// from the hub — the inbox's rules, the mail accounts, a source's own triage rules (self_settings_sources.go). The hub lists them with
// its own (extwire.HubSettingsList) and hands an action on one of them here (extwire.HubSettingsTool); the card on
// the web app is the hub's (waitInteraction). The registry is the hub's, moved as it was.

// selfSettings are the manager's settings (mail only with mail set up).
func (h *Manager) selfSettings() []selfsettings.Setting {
	l := h.userLang()
	rulesTitle := ss(l, "title_inbox_rules")
	out := append(h.sourceRulesSettings(),
		selfsettings.Setting{Key: "inbox.rules", Title: rulesTitle,
			About: "the user's own rules for sorting the inbox (needs you / for your information / noise), in their words; they win over the defaults " +
				"(a source with rules of its own, inbox.rules.<plugin>, uses those instead)",
			Value: `a string (the whole rules text; "" clears it and falls back to hub.json)`,
			Get:   func(ctx context.Context) (string, error) { return selfsettings.OrNone(h.inboxRules(ctx)), nil },
			Set: func(ctx context.Context, v json.RawMessage) (*selfsettings.Change, error) {
				return h.textSetting(ctx, v, rulesTitle, h.inboxRules, "inbox.rules")
			}})
	if h.store != nil {
		out = append(out, h.downloadMirrorsSetting(), h.blockedCodexHomesSetting(), h.blockedSourcesSetting())
	}
	out = append(out, h.extensionSettings()...) // extension.<id> (self_settings_extensions.go)
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

// settingsList is extwire.HubSettingsList's answer.
func (h *Manager) settingsList(ctx context.Context) []extwire.Setting {
	out := []extwire.Setting{}
	for _, s := range h.selfSettings() {
		out = append(out, extwire.Setting{Key: s.Key, Title: s.Title, About: s.About, Current: s.Current(ctx), Value: s.Value, Actions: s.Actions(),
			Risk: s.Risk, Applies: s.Applies, Schema: s.Schema})
	}
	return out
}

// ss is a hub-self_settings text in l.
func ss(l i18n.Lang, name string, args ...i18n.Args) string {
	return i18n.T(l, "hub-self_settings."+name, args...)
}

// clipped is a value as the card shows it, in l.
func clipped(l i18n.Lang, s string) string {
	if strings.TrimSpace(s) == "" {
		return ss(l, "none")
	}
	return clip(oneLine(s), 120)
}

// changeSummary is the card's "change title: before → after" (in Chinese).
func changeSummary(l i18n.Lang, title, before, after string) string {
	return ss(l, "change", i18n.Args{"title": title, "before": clipped(l, before), "after": clipped(l, after)})
}

func (h *Manager) settingText(ctx context.Context, key, fallback string) string {
	if h.store != nil {
		var v string
		if ok, err := h.store.Setting(ctx, key, &v); err == nil && ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return strings.TrimSpace(fallback)
}

func (h *Manager) inboxRules(ctx context.Context) string {
	return h.settingText(ctx, "inbox.rules", h.cfg.Inbox.Rules)
}

// textSetting changes a text setting kept in the manager's settings under key ("" deletes the override).
func (h *Manager) textSetting(ctx context.Context, v json.RawMessage, title string, now func(context.Context) string, key string) (*selfsettings.Change, error) {
	var text string
	if err := json.Unmarshal(v, &text); err != nil {
		return nil, errors.New("value must be a string")
	}
	text = strings.TrimSpace(text)
	before := now(ctx)
	l := h.userLang()
	if text == before {
		return &selfsettings.Change{Summary: ss(l, "no_change", i18n.Args{"title": title})}, nil
	}
	if h.store == nil {
		return nil, errors.New("no database on this manager")
	}
	return &selfsettings.Change{Summary: changeSummary(l, title, before, text),
		Apply: func(ctx context.Context, _ map[string]string) (string, error) {
			if err := h.store.PutSetting(ctx, key, text); err != nil {
				return "", err
			}
			return key + " updated; it applies from the next items sorted.", nil
		}}, nil
}

func (h *Manager) toolPersonaSettings(ctx context.Context, machineID, sessionID string, args json.RawMessage) (string, error) {
	var a selfsettings.Call
	if err := json.Unmarshal(args, &a); err != nil {
		return "", fmt.Errorf("invalid arguments: %w", err)
	}
	s, ok := selfsettings.Find(h.selfSettings(), a.Key)
	if !ok {
		return "", fmt.Errorf("no setting %q (action list shows them)", a.Key)
	}
	if a.Action == "get" {
		return s.Get(ctx)
	}
	change, err := s.Propose(ctx, a)
	if err != nil {
		return "", err
	}
	if change.Apply == nil {
		return s.Unchanged(), nil
	}
	if len(change.Fields) == 0 && !change.Confirm {
		before := s.Current(ctx)
		applied, err := change.Apply(ctx, nil)
		if err != nil {
			return "", err
		}
		return s.Saved(ctx, before, change, applied), nil
	}
	shown, _ := json.Marshal(map[string]string{"setting": s.Title, "action": a.Action})
	ix := proto.Interaction{ID: "ix_" + randomHex(6), MachineID: machineID, SessionID: sessionID, Kind: proto.IxPermission,
		ToolName: "persona_settings", Summary: change.Summary, ToolInput: shown, Fields: change.Fields, SessionTitle: "Persona",
		CreatedAt: time.Now().UTC(), ExpiresAt: time.Now().Add(15 * time.Minute).UTC()}
	outcome, err := h.waitPrepared(ctx, ix, approval.Operation{
		Replacement: machineID + "\x00" + sessionID + "\x00setting\x00" + s.Key,
		Denied:      "The user declined the change: nothing changed.",
		Unanswered:  prompts.RenderSettingUnanswered(),
		Apply: func(ctx context.Context, r proto.Resolution) (string, error) {
			// Before clarification the original caller still owns this apply. If it
			// stopped waiting while the answer arrived, preserve the old no-caller/
			// no-change behavior. A clarified apply receives the final owner action's
			// live context from the coordinator instead.
			if err := ctx.Err(); err != nil {
				return "", fmt.Errorf("the change was approved after its caller stopped waiting: nothing changed (%w)", err)
			}
			current, ok := selfsettings.Find(h.selfSettings(), a.Key) // the registry may have changed too
			if !ok {
				return "", approval.ErrStale
			}
			return current.Approve(ctx, a, change.Summary, r.Values)
		},
	})
	return outcome.Text, err
}
