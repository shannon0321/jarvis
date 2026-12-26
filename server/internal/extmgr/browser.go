package extmgr

// The assistant driving a browser on the user's Macs through ego lite: the built-in plugin ego, off until the user
// turns it on, then Mac by Mac. While it is off no node is asked about ego, the assistant
// has no browser_* tools and each Mac's Browser says only that it is off. Like the plugin cua (computer.go), whose
// settings, switch and tool results it shares.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/extension"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

const egoExtensionID = "ego"

func egoManifest(h *Manager) *extension.Manifest {
	t := func(key string) string { return i18n.T(i18n.Default, "hub-browser.manifest_"+key) }
	label := func(key string) string { return jsonString(t(key)) }
	config := `{
  "type": "object",
  "properties": {
    "machines": {"type": "array", "title": ` + label("machines_title") + `, "description": ` + label("machines_description") + `, "items": {"type": "string", "format": "machine", "x-os": ["darwin"]}, "uniqueItems": true},
    "confirm": {"type": "boolean", "title": ` + label("confirm_title") + `, "description": ` + label("confirm_description") + `, "default": false}
  }
}`
	items, _ := json.Marshal([]extension.ComputerItem{{ID: egoExtensionID, Name: "ego lite"}})
	return &extension.Manifest{ManifestVersion: extension.ManifestVersion, ID: egoExtensionID, Name: t("name"), Version: h.version,
		Description: t("description"),
		Homepage:    "https://lite.ego.app", Contributes: map[string]json.RawMessage{"browser": items},
		Configuration: json.RawMessage(config), Node: builtinNode("machines")}
}

// browserOf is m's proto.Machine.Browser: nil unless m is a Mac and the hub has the plugin. While the plugin is off it
// says only that (PluginOff: m's switch turns it on); else the last status its node gave, with Enabled when the plugin
// is on for m.
func (h *Manager) browserOf(m *Machine) *proto.Browser {
	s := h.machineExtension(egoExtensionID)
	m.mu.Lock()
	darwin, last := m.info.OS == "darwin", m.browser
	m.mu.Unlock()
	switch {
	case !darwin || !s.On && !s.Off:
		return nil
	case s.Off:
		return &proto.Browser{PluginOff: true}
	}
	b := proto.Browser{}
	if last != nil {
		b = *last
	}
	b.Enabled = slices.Contains(s.Machines, m.cfg.ID)
	return &b
}

// refreshBrowser asks m's node what it has of ego lite now, while the plugin is on for m and m is online; the machine
// list goes out again when that changed.
func (h *Manager) refreshBrowser(ctx context.Context, m *Machine) *proto.Browser {
	if b := h.browserOf(m); b == nil || !b.Enabled || !m.isOnline() {
		return b
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	asked := time.Now()
	var b proto.Browser
	if err := m.callBuiltin(ctx, "browser.status", map[string]any{}, &b); err != nil {
		if !strings.Contains(err.Error(), "unknown method") {
			return h.browserOf(m)
		}
		b = proto.Browser{Note: i18n.T(i18n.Default, "hub-browser.note_outdated")}
	}
	if h.keepBrowser(m, b, asked) {
		h.broadcastMachines()
	}
	return h.browserOf(m)
}

// keepBrowser stores what m's node answered unless what is kept is newer (by the node's checked; else when asked),
// as keepComputer does; true when what is kept changed.
func (h *Manager) keepBrowser(m *Machine, b proto.Browser, asked time.Time) bool {
	when := b.Checked
	if when.IsZero() {
		when = asked
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if when.Before(m.browserAt) {
		return false
	}
	old := m.browser
	m.browser, m.browserAt = &b, when
	return old == nil || !sameBrowser(*old, b)
}

// sameBrowser: the same apart from when it was checked; the job and the displays by value.
func sameBrowser(a, b proto.Browser) bool {
	a.Checked, b.Checked = time.Time{}, time.Time{}
	return reflect.DeepEqual(a, b)
}

// browserChanged: the plugin was turned on or off, or its machines changed: ask the Macs it is on for again.
func (h *Manager) browserChanged(ctx context.Context) {
	for _, m := range h.machinesNow() {
		if b := h.browserOf(m); b != nil && b.Enabled && m.isOnline() {
			go h.refreshBrowser(ctx, m)
		}
	}
	h.broadcastMachines()
}

// getBrowser: GET /api/v1/machines/{mid}/browser, what the Mac has of ego lite now (the machine page asks when it
// opens, and again while its setup goes on). 404 when it is not a Mac or the hub has no such plugin.
func (h *Manager) getBrowser(w http.ResponseWriter, r *http.Request, m *Machine) {
	b := h.refreshBrowser(r.Context(), m)
	if b == nil {
		writeErr(w, http.StatusNotFound, i18n.Err("hub-browser.err_off"))
		return
	}
	writeJSON(w, i18n.BrowserStatus(h.requestLang(r), b))
}

// putBrowser: PUT /api/v1/machines/{mid}/browser {"enabled": bool}, the machine page's switch (the plugin's machines).
func (h *Manager) putBrowser(w http.ResponseWriter, r *http.Request, m *Machine) {
	var in struct {
		Enabled bool `json:"enabled"`
	}
	if err := decodeJSONBody(w, r, &in, 4<<10); err != nil {
		h.writeComputerBodyErr(w, r, err)
		return
	}
	if h.browserOf(m) == nil {
		writeErr(w, http.StatusNotFound, i18n.Err("hub-browser.err_off"))
		return
	}
	if err := h.switchMachine(r.Context(), egoExtensionID, m.cfg.ID, in.Enabled, actor(r)); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, i18n.BrowserStatus(h.requestLang(r), h.refreshBrowser(r.Context(), m)))
}

// postBrowserJob: POST /api/v1/machines/{mid}/browser/{install|open|cancel}, the machine page's "Install ego lite", "Open
// ego lite" and "Cancel"; the node runs it in the background, its state comes back as Browser.job.
func (h *Manager) postBrowserJob(w http.ResponseWriter, r *http.Request, m *Machine) {
	action := r.PathValue("action")
	if action != "install" && action != "open" && action != "cancel" {
		writeErr(w, http.StatusNotFound, i18n.ErrEnglish("hub-computer.err_unknown_action"))
		return
	}
	if b := h.browserOf(m); b == nil || !b.Enabled {
		writeErr(w, http.StatusNotFound, i18n.Err("hub-browser.err_not_enabled"))
		return
	}
	if !m.isOnline() {
		writeErr(w, http.StatusConflict, i18n.Err("hub-browser.err_offline"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	asked := time.Now()
	var b proto.Browser
	if err := m.callBuiltin(ctx, "browser."+action, map[string]any{}, &b); err != nil {
		if strings.Contains(err.Error(), "unknown method") {
			err = i18n.Err("hub-browser.err_outdated_install")
		}
		h.writeComputerErr(w, r, http.StatusConflict, err)
		return
	}
	h.logf("[%s] browser %s", m.cfg.ID, action)
	if h.keepBrowser(m, b, asked) {
		h.broadcastMachines()
	}
	writeJSON(w, i18n.BrowserStatus(h.requestLang(r), h.browserOf(m)))
}

// ---- the assistant's tools ----
// Tool diagnostics below are model instructions and raw runtime output, not client interface copy.

func (h *Manager) browserTools() []proto.Tool {
	if s := h.machineExtension(egoExtensionID); !s.On || len(s.Machines) == 0 {
		return nil
	}
	return []proto.Tool{mcpTool("browser_run"), mcpTool("browser_look")}
}

func isBrowserTool(name string) bool { return name == "browser_run" || name == "browser_look" }

// callBrowserTool runs browser_run or browser_look for the assistant's conversation sessionID: in that conversation's
// own task space in ego, so its tabs and snapshot refs carry from one call to the next.
func (h *Manager) callBrowserTool(ctx context.Context, sessionID, name string, args json.RawMessage) proto.ToolResult {
	var a struct {
		Machine   string `json:"machine"`
		Script    string `json:"script"`
		Full      bool   `json:"full"`
		TimeoutMS int    `json:"timeout_ms"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return proto.TextResult("bad arguments: "+err.Error(), true)
	}
	m, err := h.browserMachine(a.Machine)
	if err != nil {
		return proto.TextResult(err.Error(), true)
	}
	in := map[string]any{"session": "persona-" + convID(sessionID)}
	if name == "browser_look" {
		in["look"], in["full"] = true, a.Full
	} else {
		if strings.TrimSpace(a.Script) == "" {
			return proto.TextResult("give script: the body of an async function, with task and page (tab p1) at hand", true)
		}
		in["script"], in["screenshot"], in["timeout_ms"] = a.Script, true, a.TimeoutMS
		first, _, _ := strings.Cut(strings.TrimSpace(a.Script), "\n")
		if h.machineExtension(egoExtensionID).Confirm && !h.approve(ctx, h.assistantAsker(sessionID, m.cfg.ID), name, i18n.T(h.userLang(), "hub-browser.confirm_script", i18n.Args{"machine": m.name(), "line": first}), args) {
			h.logf("[%s] browser_run declined on the phone (%d bytes)", m.cfg.ID, len(a.Script))
			return proto.TextResult("The user declined this on the phone. Do not retry it unless they ask.", true)
		}
	}
	start := time.Now()
	var res proto.ComputerResult
	callErr := m.callBuiltin(ctx, "browser.call", in, &res)
	h.logf("[%s] %s for %s: %d bytes, %v, %s", m.cfg.ID, name, convID(sessionID), len(a.Script), time.Since(start).Round(time.Millisecond),
		map[bool]string{true: "failed", false: "ok"}[callErr != nil])
	if callErr != nil {
		return proto.TextResult(callErr.Error(), true)
	}
	return browserResult(&res)
}

// browserResult preserves a script's error as a failed tool call. The node returns it in JSON alongside page metadata
// and an optional screenshot so the model can diagnose the page; transport success does not mean the script succeeded.
func browserResult(r *proto.ComputerResult) proto.ToolResult {
	out := computerResult(r)
	var result struct {
		Error string `json:"error"`
	}
	if len(r.Output) > 0 && json.Unmarshal(r.Output, &result) == nil && strings.TrimSpace(result.Error) != "" {
		out.IsError = true
	}
	return out
}

// browserMachine is the Mac the assistant named, when the plugin is on for it and it is online.
func (h *Manager) browserMachine(name string) (*Machine, error) {
	m := h.machineByName(strings.TrimSpace(name))
	ids := strings.Join(h.machineExtension(egoExtensionID).Machines, ", ")
	if ids == "" {
		ids = "none"
	}
	if m == nil {
		return nil, fmt.Errorf("no machine %q (the browser is on for: %s)", name, ids)
	}
	switch b := h.browserOf(m); {
	case b == nil:
		return nil, fmt.Errorf("%s has no browser to drive: browser use is for the user's Macs (on for: %s)", m.cfg.ID, ids)
	case !b.Enabled:
		return nil, fmt.Errorf("the browser on %s is not turned on (on for: %s). %s", m.cfg.ID, ids, h.turnOnHint(egoExtensionID, m))
	}
	if !m.isOnline() {
		return nil, fmt.Errorf("%s is offline", m.cfg.ID)
	}
	return m, nil
}
