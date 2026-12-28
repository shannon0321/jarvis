package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/extwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/selfsettings"
)

// The hub's own settings persona_settings offers (the "Control Persona
// itself" row): the tool is the assistant's (its own settings are its own: "About me", its launcher, …), which lists
// these (app.call settings.list) and hands the actions on them to the hub (app.tool persona_settings). One registry:
// each setting says what it is, how to read it and how a change is made. Reads are free; non-secret changes apply
// immediately and return before → after. Only changes that ask the user to type a secret (fields) show a card on the
// phone so the password never passes through the model. Some things are never here: the hub's and devices' tokens,
// pairing, which machines the hub reaches, permission modes.

// selfSettings is the registry of the hub's own for manager from; the manager's (the inbox's rules, mail, the sources'
// own rules) are listed beside them (managerSettings).
func (h *Hub) selfSettings(from string) []selfsettings.Setting {
	var out []selfsettings.Setting
	if h.store != nil {
		out = append(out, h.blockedClaudeDirsSetting())
	}
	if h.push != nil && h.push.store != nil { // the switch lives in hub_settings
		out = append(out, h.pushGradingSelfSetting())
	}
	if h.push != nil {
		out = append(out, h.devicePrefsSetting())
	}
	out = append(out, h.updateSettingsSelf()...)
	out = append(append(out, h.uiLanguageSetting()), h.machineSettings()...)
	if h.managerStore() != nil {
		out = append(out, h.assistantNameSetting(from))
	}
	for _, a := range devicewire.AgentSettings {
		out = append(out, h.agentCLISetting(a.CLI, a.List, a.Set))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

func (h *Hub) toolPersonaSettings(ctx context.Context, from string, m *Machine, sessionID string, args json.RawMessage,
	report func(proto.MCPWaitKind)) (string, error) {
	var a selfsettings.Call
	if err := json.Unmarshal(args, &a); err != nil {
		return "", fmt.Errorf("invalid arguments: %w", err)
	}
	s, ok := selfsettings.Find(h.selfSettings(from), a.Key) // the list is the assistant's (it adds its own: settings.list)
	if !ok {
		for _, ms := range h.managerSettings(ctx, from) { // the caller's (mail, the sources' own rules): it does the change
			if ms.Key == a.Key {
				return h.managerSettingsTool(ctx, from, a.Action, map[string]any{"machine_id": m.cfg.ID, "session_id": sessionID,
					"arguments": args})
			}
		}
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
	ix := proto.Interaction{ID: "ix_" + randomHex(6), MachineID: m.cfg.ID, SessionID: sessionID, Kind: proto.IxPermission,
		ToolName: "persona_settings", Summary: change.Summary, ToolInput: shown, Fields: change.Fields, SessionTitle: "Persona",
		CreatedAt: time.Now().UTC(), ExpiresAt: time.Now().Add(15 * time.Minute).UTC()}
	out, err := h.waitPreparedSetting(ctx, from, ix, m.cfg.ID+"\x00"+sessionID+"\x00"+s.Key,
		func(ctx context.Context, r proto.Resolution) (string, error) {
			return s.Approve(ctx, a, change.Summary, r.Values)
		}, report)
	return out.Text, err
}

// managerSettingsTool hands persona_settings on one of manager id's own settings to it (extwire.HubSettingsTool) and
// answers what it says. A change is a card the manager shows, waits for (its own fifteen minutes) and then makes; the
// hub only passes the call on. So it waits as long as its caller does, not callBus's two minutes: those told the
// assistant the change had failed while the card stayed on the phone and was still applied when approved later
// (#5907). When the caller stops waiting, so does the manager, which withdraws its card (serveBus's Cancels). Reading
// (get) shows no card and keeps the two minutes.
func (h *Hub) managerSettingsTool(ctx context.Context, id, action string, params any) (string, error) {
	raw, err := json.Marshal(params)
	if err != nil {
		return "", err
	}
	call := h.callBus
	if action != "get" {
		call = h.callBusAsIs
	}
	var res struct {
		Text string `json:"text"`
	}
	if err := call(ctx, id, extwire.MethodHubCall, extwire.HubCall{Method: extwire.HubSettingsTool, Params: raw}, &res); err != nil {
		return "", err
	}
	return res.Text, nil
}

// managerSettings are the manager's persona_settings entries (none while it is away).
func (h *Hub) managerSettings(ctx context.Context, id string) []extwire.Setting {
	if h.busConnOf(id) == nil {
		return nil
	}
	var res struct {
		Settings []extwire.Setting `json:"settings"`
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := h.extCallTo(ctx, id, extwire.HubSettingsList, map[string]any{}, &res); err != nil {
		h.logf("settings: the manager's: %v", err)
	}
	return res.Settings
}
