package extmgr

// Operating the user's Macs for the assistant through Cua Driver: the built-in plugin cua, off until the user turns
// it on, then machine by machine; the first Mac's switch turns it on with that Mac (switchMachine). While it is off no
// node is asked about cua-driver, the assistant has no computer_* tools and each Mac's Computer says only that it is
// off.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/extension"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/lcuconfirm"
	"github.com/shannon0321/jarvis/server/internal/mcpwait"
	"github.com/shannon0321/jarvis/server/internal/protectedapps"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

const cuaExtensionID = "cua"

// cuaConfig is the plugin's settings: the machines it is on for (turned on and off on each machine's page) and
// whether the assistant asks on the phone before it acts.
const cuaConfig = `{
  "type": "object",
  "properties": {
    "machines": {"type": "array", "title": "能操控的电脑", "description": "打开的 Mac，助手才能操控。开关即时生效，和它机器页上的「允许助手操控这台电脑」是同一个", "items": {"type": "string", "format": "machine", "x-os": ["darwin"]}, "uniqueItems": true},
    "backend": {"type": "string", "title": "操控后端", "description": "Cua Driver 用 cua.ai 的驱动。LCU 用本机的 amontlabs/lcu（需要已安装的官方 ChatGPT 桌面版提供运行时，Persona 不下载、不登录它）。确认都在手机和网页上，不在 Claude 或 Codex 里。自动：装好了 LCU 和 ChatGPT 就用 LCU，否则用 Cua Driver。点击音效和 Agent 光标只对 Cua Driver 生效", "oneOf": [{"const": "cua", "title": "Cua Driver"}, {"const": "lcu", "title": "LCU"}, {"const": "auto", "title": "自动"}], "default": "cua"},
    "confirm": {"type": "boolean", "title": "操作前在手机上确认", "description": "打开后，助手每次点击、输入、按键、打开或关闭 App 之前先在手机上问你；关着时直接做，记进 hub 的日志", "default": false},
    "app_approval": {"type": "boolean", "title": "第一次操作一个 App 时先问", "description": "助手第一次在一台 Mac 上操作某个 App（或看整个屏幕）时在手机上问一次，选「一直允许」后记住，在机器页可以移除；终端、系统设置、钥匙串访问、密码管理器和 Persona 每次都问", "default": true},
    "no_auto_lock": {"type": "array", "title": "扩展开着时不自动锁屏", "description": "打开的 Mac 在扩展开着时一直不因空闲锁屏（node 持有 caffeinate，不改系统设置）；和 hub 断开 30 分钟后自动恢复。手动锁屏、合盖照常", "items": {"type": "string", "format": "machine", "x-os": ["darwin"]}, "uniqueItems": true, "x-confirm": "打开后这台 Mac 在扩展开着时一直不会因为空闲锁屏，坐在它前面的人能直接用它。和 hub 断开 30 分钟后自动恢复。"},
    "keep_awake": {"type": "boolean", "title": "操作或开着 VNC 时保持唤醒", "description": "助手操作那台 Mac、或有人在看它的画面时，它不睡、不因空闲锁屏；最后一次操作 10 分钟后、画面关掉后就撤掉，不改系统设置", "default": true},
    "click_sound": {"type": "string", "title": "点击音效", "description": "助手在 Mac 上点按时，那台 Mac 响一下系统提示音，坐在旁边的人听得到它在动。前台点击会把窗口提到前面、动真的鼠标；后台点击不动光标", "oneOf": [{"const": "none", "title": "无"}, {"const": "foreground", "title": "只前台点击"}, {"const": "all", "title": "前台和后台点击"}], "default": "none"},
    "show_cursor": {"type": "boolean", "title": "显示 Agent 的光标", "description": "助手和电脑上的 Agent 经 Cua Driver 操作时在屏幕上画一个光标，看 VNC 时知道它点在哪。改了会重启扩展打开的 Mac 上 Cua Driver 的后台进程，正在进行的操作会断一下", "default": true}
  }
}`

func cuaManifest(h *Manager) *extension.Manifest {
	items, _ := json.Marshal([]extension.ComputerItem{{ID: cuaExtensionID, Name: "Cua Driver"}})
	return &extension.Manifest{ManifestVersion: extension.ManifestVersion, ID: cuaExtensionID, Name: "操控电脑（Cua）", Version: h.version,
		Description: "让助手操控你的 Mac：看窗口和屏幕、点按、输入、截图。后端用 Cua Driver，或用 LCU（amontlabs/lcu，需要官方 ChatGPT 桌面版）。确认都在手机和网页上。",
		Homepage:    "https://github.com/trycua/cua", Contributes: map[string]json.RawMessage{"computer": items},
		Configuration: json.RawMessage(cuaConfig), Node: builtinNode("machines")}
}

// cuaSettings is the plugin's state: On when it is on, then the machines it is on for and whether to ask first; Off
// when it is there but switched off (neither: this hub has no such plugin).
type cuaSettings struct {
	On       bool     `json:"-"`
	Off      bool     `json:"-"`
	Machines []string `json:"machines"`
	Confirm  bool     `json:"confirm"`
	// KeepAwake: "Keep awake while operating or while VNC is open", on unless turned off (nil); the node holds
	// caffeinate (node/awake.go).
	KeepAwake *bool `json:"keep_awake"`
	// AppApproval: "Ask the first time an app is operated", on unless turned off (computer_apps.go).
	AppApproval *bool `json:"app_approval"`
	// NoAutoLock: the Macs "Don't auto-lock while the extension is on" is on for (computer_nolock.go).
	NoAutoLock []string `json:"no_auto_lock"`
	// ClickSound: "Click sound", none (or empty), foreground or all; the node plays it (node/cua_extras.go).
	ClickSound string `json:"click_sound"`
	// Backend: cua (Cua Driver, the default), lcu, or auto (lcu_status.go).
	Backend string `json:"backend"`
	// ShowCursor: "Show the agent's cursor", on unless turned off (computer_cursor.go).
	ShowCursor *bool `json:"show_cursor"`
}

// cursor: Cua Driver draws the agent's cursor.
func (s cuaSettings) cursor() bool { return s.ShowCursor == nil || *s.ShowCursor }

// backend is which driver the plugin is set to. Anything but lcu and auto is Cua Driver, including an empty value
// from a hub whose settings were saved before the choice existed.
func (s cuaSettings) backend() string {
	switch s.Backend {
	case "lcu", "auto":
		return s.Backend
	default:
		return "cua"
	}
}

// awake: a Mac it operates, or whose live screen is open, is kept awake.
func (s cuaSettings) awake() bool { return s.KeepAwake == nil || *s.KeepAwake }

func (h *Manager) cua() cuaSettings { return h.machineExtension(cuaExtensionID) }

// machineExtension is a built-in plugin that is turned on per Mac (cua, ego): on or not, its Macs, whether to ask first.
func (h *Manager) machineExtension(id string) cuaSettings {
	if h.extensions == nil || h.extensions.reg == nil {
		return cuaSettings{}
	}
	// A snapshot, not the registry's shared *Extension: SetEnabled and SetConfig write its record under the
	// registry lock while tells and refreshes read it here.
	p := h.extensions.reg.Snapshot(id)
	switch {
	case p == nil:
		return cuaSettings{}
	case !p.Record.Enabled:
		return cuaSettings{Off: true}
	}
	s := cuaSettings{On: true}
	_ = json.Unmarshal(h.extensions.reg.Config(p), &s)
	return s
}

// computerOf is m's proto.Machine.Computer: nil unless m is a Mac and the hub has the plugin. While the plugin is off
// it says only that (PluginOff: m's switch turns it on); else the last status the node gave, with Enabled when the
// plugin is on for m.
func (h *Manager) computerOf(m *Machine) *proto.Computer {
	s := h.cua()
	m.mu.Lock()
	darwin, last := m.info.OS == "darwin", m.computer
	m.mu.Unlock()
	switch {
	case !darwin || !s.On && !s.Off:
		return nil
	case s.Off:
		return &proto.Computer{PluginOff: true}
	}
	c := proto.Computer{}
	if last != nil {
		c = *last
	}
	c.Enabled = slices.Contains(s.Machines, m.cfg.ID)
	c.NoAutoLock = c.Enabled && slices.Contains(s.NoAutoLock, m.cfg.ID)
	return &c
}

// refreshComputer asks m's node what it has of Cua Driver now, when the plugin is on for m; the machine list goes out
// again when that changed.
func (h *Manager) refreshComputer(ctx context.Context, m *Machine) *proto.Computer {
	if c := h.computerOf(m); c == nil || !c.Enabled || !m.isOnline() {
		return c
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	asked := time.Now()
	var c proto.Computer
	if err := m.callBuiltin(ctx, "computer.status", map[string]any{"backend": h.cua().backend()}, &c); err != nil {
		if !strings.Contains(err.Error(), "unknown method") {
			return h.computerOf(m)
		}
		c = proto.Computer{Note: i18n.T(i18n.Default, "hub-computer.note_outdated")}
	}
	if h.keepComputer(m, c, asked) {
		h.broadcastMachines()
	}
	return h.computerOf(m)
}

// keepComputer stores what m's node answered, unless what is kept is newer: by when the node answered (its checked,
// set last), so a status asked after an install but answered before it does not undo it; an older node's answers,
// which have none, by when they were asked. True when what is kept changed.
func (h *Manager) keepComputer(m *Machine, c proto.Computer, asked time.Time) bool {
	when := c.Checked
	if when.IsZero() {
		when = asked
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if when.Before(m.computerAt) {
		return false
	}
	old := m.computer
	m.computer, m.computerAt = &c, when
	return old == nil || !sameComputer(*old, c)
}

// sameComputer: the same apart from when it was checked; the job and the displays by value.
func sameComputer(a, b proto.Computer) bool {
	a.Checked, b.Checked = time.Time{}, time.Time{}
	return reflect.DeepEqual(a, b)
}

// computerChanged: the plugin was turned on or off, or its machines changed: ask the Macs it is on for again.
func (h *Manager) computerChanged(ctx context.Context) {
	for _, m := range h.machinesNow() {
		if c := h.computerOf(m); c != nil && c.Enabled && m.isOnline() {
			go h.refreshComputer(ctx, m)
		}
		go h.tellNoLock(ctx, m) // on, or off again (also once the plugin is off)
		go h.tellCursor(ctx, m)
	}
	h.broadcastMachines()
}

// getComputer: GET /api/v1/machines/{mid}/computer, what the machine has of Cua Driver now (the machine page asks
// when it opens). 404 when it is not a Mac or the hub has no such plugin.
func (h *Manager) getComputer(w http.ResponseWriter, r *http.Request, m *Machine) {
	c := h.refreshComputer(r.Context(), m)
	if c == nil {
		writeErr(w, http.StatusNotFound, i18n.Err("hub-computer.err_off"))
		return
	}
	writeJSON(w, i18n.ComputerStatus(h.requestLang(r), c))
}

// putComputer: PUT /api/v1/machines/{mid}/computer {"enabled"?, "no_auto_lock"?}, the machine page's
// switches: they go into the plugin's machines and per-Mac lists.
func (h *Manager) putComputer(w http.ResponseWriter, r *http.Request, m *Machine) {
	var in struct {
		Enabled *bool `json:"enabled"`
		// "Don't auto-lock while the extension is on" for this Mac (the app asked first).
		NoAutoLock *bool `json:"no_auto_lock"`
	}
	if err := decodeJSONBody(w, r, &in, 4<<10); err != nil {
		h.writeComputerBodyErr(w, r, err)
		return
	}
	if h.computerOf(m) == nil {
		writeErr(w, http.StatusNotFound, i18n.Err("hub-computer.err_off"))
		return
	}
	if in.Enabled != nil {
		if err := h.switchMachine(r.Context(), cuaExtensionID, m.cfg.ID, *in.Enabled, actor(r)); err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
	}
	if in.NoAutoLock != nil {
		if err := h.setExtensionList(r.Context(), cuaExtensionID, "no_auto_lock", m.cfg.ID, *in.NoAutoLock); err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		h.logf("[%s] no auto lock %v", m.cfg.ID, *in.NoAutoLock)
	}
	writeJSON(w, i18n.ComputerStatus(h.requestLang(r), h.refreshComputer(r.Context(), m)))
}

// switchMachine is a machine page's switch for a built-in per-Mac plugin (cua, ego). Turning it on while the plugin is
// off turns the plugin on too, for that Mac alone: every Mac showed off, so one the plugin kept from before is not
// turned on unasked. Under switchMu, so a second Mac's switch finds the plugin on and adds itself.
func (h *Manager) switchMachine(ctx context.Context, id, machine string, on bool, actor string) error {
	h.extensions.switchMu.Lock()
	defer h.extensions.switchMu.Unlock()
	if !on || !h.machineExtension(id).Off {
		return h.setExtensionMachine(ctx, id, machine, on)
	}
	// The list is written first, while nothing acts on it.
	if err := h.editExtensionList(ctx, id, "machines", func([]string) []string { return []string{machine} }); err != nil {
		return err
	}
	return h.setByUser(ctx, id, true, actor)
}

// setExtensionMachine turns a per-Mac plugin on or off for a machine: its config's machines (the machine page's switch,
// the same as the plugin page's).
func (h *Manager) setExtensionMachine(ctx context.Context, extension, machine string, on bool) error {
	return h.setExtensionList(ctx, extension, "machines", machine, on)
}

// setExtensionList puts machine in, or takes it out of, the plugin's machine list key.
func (h *Manager) setExtensionList(ctx context.Context, extension, key, machine string, on bool) error {
	return h.editExtensionList(ctx, extension, key, func(list []string) []string {
		list = slices.DeleteFunc(list, func(id string) bool { return id == machine })
		if on {
			list = append(list, machine)
		}
		return list
	})
}

// editExtensionList saves the plugin's machine list key as edit makes it of the saved one.
func (h *Manager) editExtensionList(ctx context.Context, extension, key string, edit func([]string) []string) error {
	p := h.extensions.reg.Get(extension)
	if p == nil {
		return i18n.ErrEnglish("hub-computer.err_no_extension", i18n.Args{"extension": extension})
	}
	cfg := map[string]any{}
	_ = json.Unmarshal(h.extensions.reg.Config(p), &cfg)
	var list []string
	if raw, err := json.Marshal(cfg[key]); err == nil {
		_ = json.Unmarshal(raw, &list)
	}
	cfg[key] = edit(list)
	raw, _ := json.Marshal(cfg)
	return h.extensions.reg.SetConfig(ctx, extension, raw, "app")
}

// postComputerJob: POST /api/v1/machines/{mid}/computer/{install|grant|cancel}, the machine page's "Install Cua
// Driver", "Grant access" and "Cancel". The node runs the job in the background; its state comes back as Computer.job
// (the page asks again while it runs). Also "Lock" (lock: the node sleeps the display now) and the app's word that it
// is unlocking the Mac over its live screen (unlocking: only logged, who and which Mac; the password goes to the Mac
// alone), #1507 a-2.
func (h *Manager) postComputerJob(w http.ResponseWriter, r *http.Request, m *Machine) {
	action := r.PathValue("action")
	if action != "install" && action != "grant" && action != "cancel" && action != "lock" && action != "unlocking" {
		writeErr(w, http.StatusNotFound, i18n.ErrEnglish("hub-computer.err_unknown_action"))
		return
	}
	if c := h.computerOf(m); c == nil || !c.Enabled {
		writeErr(w, http.StatusNotFound, i18n.Err("hub-computer.err_not_enabled"))
		return
	}
	if action == "unlocking" {
		who := principalOf(r.Context()).Name
		if who == "" {
			who = "the hub's token"
		}
		h.logf("[%s] unlocked over its live screen from %s", m.cfg.ID, who)
		writeJSON(w, i18n.ComputerStatus(h.requestLang(r), h.computerOf(m)))
		return
	}
	if !m.isOnline() {
		writeErr(w, http.StatusConflict, i18n.Err("hub-computer.err_offline"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	asked := time.Now()
	var c proto.Computer
	if err := m.callBuiltin(ctx, "computer."+action, map[string]any{"backend": h.cua().backend()}, &c); err != nil {
		if strings.Contains(err.Error(), "unknown method") {
			err = i18n.Err("hub-computer." + map[bool]string{true: "err_outdated_lock", false: "err_outdated_install"}[action == "lock"])
		}
		h.writeComputerErr(w, r, http.StatusConflict, err)
		return
	}
	h.logf("[%s] computer %s", m.cfg.ID, action)
	if h.keepComputer(m, c, asked) {
		h.broadcastMachines()
	}
	writeJSON(w, i18n.ComputerStatus(h.requestLang(r), h.computerOf(m)))
}

// writeComputerErr localizes recognized node text only at the HTTP boundary, after RPC has erased Go error types.
// Keep apierr's status/code/retry metadata and the original error for clients with no language preference.
func (h *Manager) writeComputerErr(w http.ResponseWriter, r *http.Request, status int, err error) {
	l := h.requestLang(r)
	body := apierr.Body(status, "", err)
	body["error"] = i18n.ComputerText(l, i18n.Localize(err, l))
	writeErrorBody(w, status, body)
}

func (h *Manager) writeComputerBodyErr(w http.ResponseWriter, r *http.Request, err error) {
	var large *http.MaxBytesError
	if errors.As(err, &large) {
		writeErrCode(w, http.StatusRequestEntityTooLarge, proto.CodeTooLarge,
			i18n.ErrEnglish("hub-computer.err_body_large", i18n.Args{"limit": large.Limit}))
		return
	}
	writeErr(w, http.StatusBadRequest, i18n.ErrEnglish("hub-computer.err_bad_body", i18n.Args{"err": err.Error()}))
}

// ---- the assistant's tools ----
// Tool diagnostics below are model instructions and raw runtime output, not client interface copy.

// computerTools are the assistant's tools while the plugin is on for some machine.
func (h *Manager) computerTools() []proto.Tool {
	if s := h.cua(); !s.On || len(s.Machines) == 0 {
		return nil
	}
	return []proto.Tool{mcpTool("computer_state"), mcpTool("computer_run")}
}

func isComputerTool(name string) bool { return name == "computer_state" || name == "computer_run" }

// computerMost: the most of a tool's JSON the model gets back (a window's tree runs long; it can narrow with query).
const computerMost = 60000

// callComputerTool runs computer_state or computer_run for the assistant's conversation sessionID.
func (h *Manager) callComputerTool(ctx context.Context, sessionID, name string, args json.RawMessage) proto.ToolResult {
	var a struct {
		Machine    string          `json:"machine"`
		App        string          `json:"app"`
		Query      string          `json:"query"`
		Screenshot *bool           `json:"screenshot"`
		Script     string          `json:"script"`
		Steps      json.RawMessage `json:"steps"`
		Observe    json.RawMessage `json:"observe"`
		TimeoutMS  int             `json:"timeout_ms"`
		// PID and WindowID name the process and window when app has more than one (computer_window.go, #7591).
		PID      int `json:"pid"`
		WindowID int `json:"window_id"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return proto.TextResult("bad arguments: "+err.Error(), true)
	}
	m, err := h.computerMachine(a.Machine)
	if err != nil {
		return proto.TextResult(err.Error(), true)
	}
	session := cuaConversationLabel(sessionID)
	lcu := h.callBackend(m) == "lcu"
	at := h.refusalMac(m)
	// Steps Cua Driver would not run as given are refused before anything is asked of the Mac, with the call that
	// works. LCU's steps are translated into its JavaScript, which opens apps and presses keys its own way; on auto,
	// until the Mac is known to be on LCU, the call is Cua Driver's run_steps (the fix, a script, works on both).
	if name == "computer_run" && !lcu && a.Script == "" {
		if why := stepsRefusal(at, a.Steps); why != "" {
			h.logf("[%s] computer_run refused before it ran: %s", m.cfg.ID, computerLogWhat("run_steps", "", a.Steps))
			return proto.TextResult(why, true)
		}
	}
	if a.PID != 0 || a.WindowID != 0 {
		switch {
		case lcu:
			return proto.TextResult("pid and window_id are Cua Driver's: this machine's computer-use backend is LCU; name the app", true)
		case a.Script != "":
			return proto.TextResult("pid and window_id go with steps, not a script (a script names its apps with cua.getApp(\"…\"))", true)
		}
		// The app they are, for the checks and approvals below, which go by app: never the model's word for it.
		if a.App, a.PID, err = h.computerTarget(ctx, m, session, sessionID, a.App, a.PID, a.WindowID); err != nil {
			return proto.TextResult(err.Error(), true)
		}
	}
	declined := func(what string) proto.ToolResult {
		h.logf("[%s] %s declined on the phone (%s)", m.cfg.ID, name, what)
		return proto.TextResult("The user declined this on the phone. Do not retry it unless they ask.", true)
	}
	apps, whole := callApps(name, a.App, a.Script, a.Steps)
	if name == "computer_state" {
		if _, ok := h.approveApps(ctx, m, h.assistantAsker(sessionID, m.cfg.ID), name, apps, whole, args, nil); !ok {
			return declined("look")
		}
		shot := a.Screenshot == nil || *a.Screenshot
		return h.computerState(ctx, m, session, sessionID, a.App, a.Query, shot, a.PID, a.WindowID)
	}
	var tool string
	in := map[string]any{}
	switch {
	case a.Script != "" && len(a.Steps) > 0:
		return proto.TextResult("give script or steps, not both", true)
	case a.Script != "":
		if lcu {
			tool, in["code"] = "js", a.Script
			if a.TimeoutMS > 0 {
				in["timeout_ms"] = a.TimeoutMS
			}
		} else {
			tool, in["script"] = "run_script", a.Script
			if a.TimeoutMS > 0 {
				in["timeout_ms"] = a.TimeoutMS
			}
		}
	case len(a.Steps) > 0:
		if lcu {
			code, err := lcuconfirm.StepsJS(a.App, a.Steps)
			if err != nil {
				return proto.TextResult(err.Error(), true)
			}
			tool, in["code"] = "js", code
		} else {
			tool, in["steps"] = "run_steps", a.Steps
			if res := h.pinSteps(ctx, m, session, sessionID, a.App, a.PID, a.WindowID, a.Steps, in); res != nil {
				return *res
			}
			if len(a.Observe) > 0 {
				in["observe"] = a.Observe
			}
		}
	default:
		return proto.TextResult("give script (run_script) or steps (run_steps)", true)
	}
	if tool == "run_script" {
		if res := h.scriptProcesses(ctx, m, session, sessionID, a.Script); res != nil {
			return *res
		}
	}
	// Never System Settings or a permission prompt (#4336, #7560, computer_protected.go), before any card.
	if a.Script != "" && !whole {
		h.logf("[%s] computer_run refused: a script whose apps cannot all be read", m.cfg.ID)
		return proto.TextResult(protectedapps.UnreadableScript, true)
	}
	var known []protectedapps.App
	// guard checks this call, or one of its steps alone, on the Mac as it is now (protectedapps.Look.CheckOn). LCU
	// asks before touching any app, and those questions are refused for these (computer_lcu.go): it only checks names
	// here.
	guard := func(string, map[string]any) protectedapps.Verdict { return protectedapps.Verdict{} }
	if lcu {
		for _, x := range h.appsOn(ctx, m, apps, nil) {
			if protectedApp(x) {
				h.logf("[%s] computer_run refused: protected app %s", m.cfg.ID, strings.TrimPrefix(x.BundleID, "name:"))
				return proto.TextResult(protectedapps.Refusal(at, "it would operate "+x.Name), true)
			}
		}
	} else {
		guard = func(tool string, in map[string]any) protectedapps.Verdict {
			raw, _ := json.Marshal(in)
			look := h.protectedLook(ctx, m, known)
			v := look.CheckOn(at, tool, raw)
			known = look.Apps()
			return v
		}
	}
	refuse := func(v protectedapps.Verdict) proto.ToolResult {
		h.logf("[%s] computer_run refused (%s): %s", m.cfg.ID, v.Rule, v.App)
		return proto.TextResult(v.Why, true)
	}
	if v := guard(tool, in); v.Why != "" {
		return refuse(v)
	}
	what := computerSummary(h.userLang(), m.name(), tool, a.Script, a.Steps)
	asked, ok := h.approveApps(ctx, m, h.assistantAsker(sessionID, m.cfg.ID), name, apps, whole, args, known)
	refused := !ok || (h.cua().Confirm && !asked && !h.approve(ctx, h.assistantAsker(sessionID, m.cfg.ID), name, what, args))
	if refused {
		return declined(computerLogWhat(tool, a.Script, a.Steps))
	}
	if asked || h.cua().Confirm { // a card may have waited minutes: look again
		if v := guard(tool, in); v.Why != "" {
			return refuse(v)
		}
	}
	start := time.Now()
	var res *proto.ComputerResult
	var stopped string
	if !lcu && tool == "run_steps" && unnamedSteps(a.App, a.Steps) {
		res, stopped, err = h.runStepsOneByOne(ctx, m, session, sessionID, a.Steps, a.Observe, func(step json.RawMessage) protectedapps.Verdict {
			return guard("run_steps", map[string]any{"steps": []json.RawMessage{step}})
		})
	} else {
		res, err = h.computerCall(ctx, m, session, sessionID, tool, in)
	}
	h.logf("[%s] computer_run for %s: %s, %v, %s", m.cfg.ID, convID(sessionID), computerLogWhat(tool, a.Script, a.Steps),
		time.Since(start).Round(time.Millisecond), map[bool]string{true: "failed", false: "ok"}[err != nil || stopped != ""])
	if err != nil {
		return proto.TextResult(err.Error(), true)
	}
	if stopped != "" {
		return proto.TextResult(stopped, true)
	}
	out := computerResult(res)
	if tool == "run_steps" {
		if notes := unverifiedSteps(res.Output); len(notes) > 0 {
			out.Content[0].Text += "\n" + strings.Join(notes, "\n")
		}
	}
	return out
}

// computerMachine is the machine the assistant named, when the plugin is on for it, it is a Mac and it is online.
func (h *Manager) computerMachine(name string) (*Machine, error) {
	m := h.machineByName(strings.TrimSpace(name))
	if m == nil {
		return nil, fmt.Errorf("no machine %q (machines: %s)", name, h.computerMachineIDs())
	}
	switch c := h.computerOf(m); {
	case c == nil:
		return nil, fmt.Errorf("%s cannot be operated: computer use is for the user's Macs (on for: %s)", m.cfg.ID, h.computerMachineIDs())
	case !c.Enabled:
		return nil, fmt.Errorf("operating %s is not turned on (on for: %s). %s", m.cfg.ID, h.computerMachineIDs(), h.turnOnHint(cuaExtensionID, m))
	}
	if !m.isOnline() {
		return nil, fmt.Errorf("%s is offline", m.cfg.ID)
	}
	return m, nil
}

// turnOnHint says how m gets its switch for the built-in plugin id: on its page, or by persona_settings when the user
// asks. A set replaces the plugin's list, so the call names the Macs already on beside m.
func (h *Manager) turnOnHint(id string, m *Machine) string {
	list, _ := json.Marshal(append(slices.Clone(h.machineExtension(id).Machines), m.cfg.ID))
	return fmt.Sprintf(`The user turns it on with the switch on that computer's page in the app; if they ask you to, use persona_settings {"action":"set","key":"extension.%s","value":{"enabled":true,"machines":%s}}.`, id, list)
}

func (h *Manager) computerMachineIDs() string {
	ids := h.cua().Machines
	if len(ids) == 0 {
		return "none"
	}
	return strings.Join(ids, ", ")
}

// computerState: one window of app (its accessibility tree, and its screenshot), or without app the whole screen and
// the apps and windows on it.
func (h *Manager) computerState(ctx context.Context, m *Machine, session, conversation, app, query string, shot bool, pid, windowID int) proto.ToolResult {
	if h.callBackend(m) == "lcu" {
		res, err := h.computerCall(ctx, m, session, conversation, "js", map[string]any{"code": lcuconfirm.StateJS(app, query)})
		if err != nil {
			return proto.TextResult(err.Error(), true)
		}
		if !shot {
			res.Image = nil
		}
		return computerResult(res)
	}

	if app == "" && pid == 0 {
		tree, err := h.computerCall(ctx, m, session, conversation, "get_accessibility_tree", map[string]any{})
		if err != nil {
			return proto.TextResult(err.Error(), true)
		}
		out := computerResult(tree)
		if shot {
			desk, err := h.computerCall(ctx, m, session, conversation, "get_desktop_state", map[string]any{})
			if err != nil {
				return proto.TextResult(err.Error(), true)
			}
			if desk.Image != nil {
				out.Content = append(out.Content, proto.Content{Type: "image", Data: desk.Image.Data, MimeType: desk.Image.Mime})
			}
		}
		return out
	}
	// The window: the one given; of an app with several processes (or of the process given), the one chosen
	// (computer_window.go); else the one Cua Driver's own lookup picks (the app's frontmost). Then its state under the
	// same session label, so its element tokens work in computer_run.
	if windowID == 0 {
		pick, err := h.chooseWindow(ctx, m, session, conversation, app, pid)
		switch {
		case err != nil && pid != 0:
			return proto.TextResult(err.Error(), true)
		case err != nil: // the windows not read (an LCU machine on auto, say): Cua Driver's own lookup, as before
		case len(pick.Candidates) > 0:
			return ambiguousWindows(app, "computer_state", pick, false)
		case pick.Processes > 1 || pid != 0 && pick.WindowID != 0:
			pid, windowID = pick.PID, pick.WindowID
		case pid != 0:
			return proto.TextResult(fmt.Sprintf("pid %d (%s) has no window to read", pid, app), true)
		}
	}
	if windowID == 0 {
		script := "const a = await cua.getApp(" + jsString(app) + "); return {pid: a.pid, window_id: a.windowId};"
		found, err := h.computerCall(ctx, m, session, conversation, "run_script", map[string]any{"script": script})
		if err != nil {
			return proto.TextResult(err.Error(), true)
		}
		var r struct {
			OK    bool `json:"ok"`
			Value struct {
				PID      int `json:"pid"`
				WindowID int `json:"window_id"`
			} `json:"value"`
		}
		if json.Unmarshal(found.Output, &r) != nil || !r.OK || r.Value.WindowID == 0 {
			res := computerResult(found)
			res.IsError = true
			return res
		}
		pid, windowID = r.Value.PID, r.Value.WindowID
	}
	in := map[string]any{"pid": pid, "window_id": windowID, "include_screenshot": shot}
	if query != "" {
		in["query"] = query
	}
	state, err := h.computerCall(ctx, m, session, conversation, "get_window_state", in)
	if err != nil {
		return proto.TextResult(err.Error(), true)
	}
	return computerResult(state)
}

// callBackend is what this call should drive. Explicit lcu always does. auto does once a status has come back saying
// the Mac is on LCU; until then the node is told auto and decides itself, and the hub still speaks Cua Driver's tools
// (the node translates them when it picks LCU).
func (h *Manager) callBackend(m *Machine) string {
	switch h.cua().backend() {
	case "lcu":
		return "lcu"
	case "auto":
		if c := h.computerOf(m); c != nil && c.Backend == "lcu" {
			return "lcu"
		}
		return "auto"
	default:
		return "cua"
	}
}

// computerCallOnce runs one computer-use tool on m's node, as it is (computerCall handles a session that ended).
func (h *Manager) computerCallOnce(ctx context.Context, m *Machine, session, conversation, tool string, args map[string]any) (*proto.ComputerResult, error) {
	var res proto.ComputerResult
	s := h.cua()
	backend := h.callBackend(m)
	params := map[string]any{
		"session": session, "conversation": conversation, "tool": tool, "args": args,
		"backend": backend, "keep_awake": s.awake(), "click_sound": s.ClickSound,
	}
	capable := m.mcpWaitCapable()
	if callID := mcpwait.CallFrom(ctx); capable && proto.ValidMCPWaitCallID(callID) {
		params["call_id"] = callID
	}
	if !capable {
		// The old target cannot echo call_id with a nested elicitation. While it owns the RPC, say only that the wait
		// state is unknown; resolution restores whatever manager-owned card or base state is still open.
		defer mcpwait.Push(ctx, proto.MCPWaitUnknown)()
	}
	if err := m.callBuiltin(ctx, "computer.call", params, &res); err != nil {
		if backend == "lcu" && strings.Contains(err.Error(), "is not a tool") {
			return nil, errors.New(i18n.T(i18n.En, "hub-computer.err_outdated_lcu"))
		}
		return nil, err
	}
	return &res, nil
}

// computerResult is a tool's answer for the model: its JSON (cut at computerMost), then its screenshot.
func computerResult(r *proto.ComputerResult) proto.ToolResult {
	text := r.Text
	if len(r.Output) > 0 {
		text = string(r.Output)
	}
	if len(text) > computerMost {
		cut := computerMost
		for cut > 0 && !utf8.RuneStart(text[cut]) {
			cut--
		}
		text = text[:cut] + fmt.Sprintf("\n… (%d more bytes: narrow it with query)", len(text)-cut)
	}
	out := proto.TextResult(text, false)
	if r.Image != nil {
		out.Content = append(out.Content, proto.Content{Type: "image", Data: r.Image.Data, MimeType: r.Image.Mime})
	}
	return out
}

// computerSummary is what the confirmation card says, in l: on which Mac, a script's first line or the steps' actions.
// script != "" covers Cua Driver's run_script and LCU's js (tool name differs; a.Script is still passed).
func computerSummary(l i18n.Lang, machine, tool, script string, steps json.RawMessage) string {
	if script != "" {

		line, _, _ := strings.Cut(strings.TrimSpace(script), "\n")
		return i18n.T(l, "hub-computer.confirm_script", i18n.Args{"machine": machine, "line": line})
	}
	return i18n.T(l, "hub-computer.confirm_steps", i18n.Args{"machine": machine,
		"steps": strings.Join(stepActions(steps), i18n.T(l, "hub-computer.list_sep"))})
}

// computerLogWhat is the log's account of a run: the kind and the actions, never what is typed or clicked.
func computerLogWhat(tool, script string, steps json.RawMessage) string {
	if script != "" {
		return fmt.Sprintf("run_script (%d bytes)", len(script))
	}
	return "run_steps [" + strings.Join(stepActions(steps), " ") + "]"
}

// stepActions are the tools of run_steps' steps: {"tool": "click", …} or {"click": {…}}; a check alone is "check".
func stepActions(steps json.RawMessage) []string {
	var list []map[string]json.RawMessage
	_ = json.Unmarshal(steps, &list)
	out := make([]string, 0, len(list))
	for _, s := range list {
		var tool string
		if raw, ok := s["tool"]; ok {
			_ = json.Unmarshal(raw, &tool)
		}
		for k := range s {
			if tool == "" && k != "args" && k != "wait_for" && k != "expect" && k != "tool" {
				tool = k
			}
		}
		if tool == "" {
			tool = "check"
		}
		out = append(out, tool)
	}
	return out
}

// stepsRefusal is why Cua Driver would not run these steps as given, said before anything runs with the call that
// works; "" lets them go. run_steps takes only clicks, keys, typing, scrolls and drags: a launch_app step makes it
// refuse the whole call (invalid_batch), so the app is opened by a script; a protected app such a step would open gets
// protectedapps' refusal instead. press_key takes key names: a symbol fails at its step ("Unknown key name") after the
// steps before it ran, while type_text types it.
func stepsRefusal(at protectedapps.Mac, steps json.RawMessage) string {
	var list []map[string]json.RawMessage
	_ = json.Unmarshal(steps, &list)
	var opens []string
	for _, s := range list {
		if opened, ok := protectedapps.LaunchTarget(s); ok {
			if protectedapps.Is(opened, opened) {
				return protectedapps.Refusal(at, "it would operate "+opened)
			}
			if opened == "" {
				opened = "App name"
			}
			opens = append(opens, "await cua.launch("+jsString(opened)+");")
		}
	}
	if len(opens) > 0 {
		apps, then := "the app", ""
		if len(opens) > 1 {
			apps = "the apps"
		}
		if len(opens) < len(list) {
			then = ", then send the other steps"
		}
		return "Nothing was done: launch_app cannot be a step (Cua Driver refuses it in run_steps). Open " + apps +
			" with script `" + strings.Join(opens, " ") + "`" + then + "."
	}
	for i, s := range list {
		var a struct {
			Key string `json:"key"`
		}
		if tool, args := stepCall(s); tool == "press_key" && json.Unmarshal(args, &a) == nil && loneSymbol(a.Key) {
			return fmt.Sprintf("Nothing was done: step %d presses %q, and press_key takes key names (return, tab, escape, "+
				"space, delete, arrows, f1-f12, a letter or digit). Type a symbol with type_text, or click the app's button "+
				"for it by its element_token.", i+1, strings.TrimSpace(a.Key))
		}
	}
	return ""
}

// stepCall is a run_steps step's tool and arguments: {"tool": …, "args": {…}}, {"tool": …, <arguments beside it>} or
// {<tool>: {…}}.
func stepCall(s map[string]json.RawMessage) (tool string, args json.RawMessage) {
	if raw, ok := s["tool"]; ok {
		_ = json.Unmarshal(raw, &tool)
		if args, ok = s["args"]; !ok {
			args, _ = json.Marshal(s)
		}
		return tool, args
	}
	for k, raw := range s {
		if k != "wait_for" && k != "expect" && k != "timeout_ms" {
			return k, raw
		}
	}
	return "", nil
}

// cuaKeySymbols are the one-character key names Cua Driver's press_key knows besides letters and digits: the
// unshifted punctuation keys of a US keyboard, and "+", which it presses as shift and "=".
const cuaKeySymbols = "=-[]';\\,./`+"

// loneSymbol: key is one character that no key of press_key's is named by ("*", "$", "×"); white space is left to Cua
// Driver, which names it.
func loneSymbol(key string) bool {
	key = strings.TrimSpace(key)
	r, size := utf8.DecodeRuneInString(key)
	return size > 0 && size == len(key) && !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune(cuaKeySymbols, r)
}

// unverifiedSteps is a line for each step of a run_steps answer whose effect Cua Driver could not confirm. A step's
// report carries only the first line of that action's own answer, which says "(unverified)" for type_text and
// set_value when the result was not read back; other actions' verification is in fields run_steps leaves out.
// Background apps (Calculator) often ignore posted keys, while a button pressed through its element token works.
func unverifiedSteps(out json.RawMessage) []string {
	var r struct {
		OneByOne bool              `json:"one_by_one"`
		Steps    []json.RawMessage `json:"steps"`
	}
	if json.Unmarshal(out, &r) != nil {
		return nil
	}
	var lines []string
	for i, raw := range r.Steps {
		if r.OneByOne { // each step's own run_steps answer (runStepsOneByOne)
			var one struct {
				Steps []json.RawMessage `json:"steps"`
			}
			if json.Unmarshal(raw, &one) != nil || len(one.Steps) != 1 {
				continue
			}
			raw = one.Steps[0]
		}
		var step struct {
			Tool    string `json:"tool"`
			OK      bool   `json:"ok"`
			Message string `json:"message"`
		}
		if json.Unmarshal(raw, &step) == nil && step.OK && strings.Contains(step.Message, "(unverified)") {
			lines = append(lines, fmt.Sprintf("Step %d (%s) is unverified: the app may have ignored it (check with "+
				"observe). To press a button, click its element_token from computer_state or observe instead.", i+1, step.Tool))
		}
	}
	return lines
}

// jsString is s as a JavaScript string literal.
func jsString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
