// Package agyhost runs one Antigravity CLI Agent Client Protocol server per
// Persona session, each in a private profile that scopes Persona's tools.
package agyhost

import (
	"bytes"
	"cmp"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/keylock"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/managerconf"
	"github.com/shannon0321/jarvis/server/internal/node/harness/agy"
	"github.com/shannon0321/jarvis/server/internal/shellcmd"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

var (
	errUnsupported = errors.New("Antigravity host isolation is unavailable on this platform")
	hostID         = lazyre.New(`^[a-z0-9][a-z0-9-]{0,63}$`)
)

type Config struct {
	Root     string
	Config   string
	Data     string
	Home     string
	NodeHome string
	Program  string
	History  string // Directory for new managed conversations, separate from the CLI account.
	// SkillMask is what an assistant conversation's server hides of the user's skill folders (the node's skill scope,
	// harness/skillscope, injected by the node); nil hides none.
	SkillMask func(home, workspace string) []string
}

type Manager struct {
	config Config
	locks  keylock.Map[string] // by host ID
	dataMu sync.Mutex
	mu     sync.Mutex
	live   map[string]*Process // host ID -> running server
}

func New(cfg Config) *Manager { return &Manager{config: cfg, live: make(map[string]*Process)} }

// Binding is a single Persona MCP gateway's scoped authorization.
type Binding struct {
	SessionID string
	Ticket    string
}

// HostDirEnv locates the protected binding for a managed host's tool shells.
const HostDirEnv = "PERSONA_AGY_HOST_DIR"

// Profile is the permission policy a server starts with. The CLI reads its
// settings once, so a session that changes profile needs a new server.
type Profile struct {
	// ReadOnly makes the CLI ask before every tool action, so the controller
	// can refuse each one that writes, runs a command or opens a page.
	ReadOnly      bool
	NativeHistory bool // Resume a conversation already stored by the terminal CLI.
	// Window is the session's checkpoint window in tokens. The server gets the
	// smallest contextWindow preset that holds it and the exact threshold in
	// AutoCompactOverrideEnv; 0 keeps the owner's.
	Window          uint32
	ContextPreset   string
	CompactOverride string
	// Assistant: one of the assistant's conversations, whose skills follow the node's skill scope (Config.SkillMask).
	Assistant bool
	// Bypass is a session that allows every action: the CLI runs Persona's own tools without asking, so no approval
	// round trip opens beside the running prompt for them. Other actions still ask the controller, which allows
	// each one by the session's mode at that moment.
	Bypass bool
}

// AutoCompactOverrideEnv is the CLI's auto-compaction threshold in tokens. A
// session's launch environment sets it to its window, so the exact number
// applies even where the contextWindow presets round it, and it replaces a
// value the node or the owner's shell holds.
const AutoCompactOverrideEnv = "AGY_CLI_AUTO_COMPACT_OVERRIDE"

//go:embed direct_env_vars.txt
var directEnvVarsRaw string

// agyNonManagedClearEnv returns the gateway and direct-BYOK env patterns stripped from non-managed
// native Google-OAuth agy sessions so daemon environment variables never bleed into OAuth sessions.
func agyNonManagedClearEnv() []string {
	out := []string{"AGY_LLM_GATEWAY_*"}
	for _, name := range strings.Fields(directEnvVarsRaw) {
		out = append(out, name)
	}
	return out
}

// Launch holds the selected AGY invocation, the program that runs it, and optional isolated overlays.
type Launch struct {
	Binary          string         `json:",omitempty"`
	Args            []string       `json:",omitempty"`
	Invocation      string         `json:",omitempty"`
	SettingsOverlay map[string]any `json:",omitempty"`
}

type launchSpec struct {
	Launch
	Workspace string
	Data      string
	Home      string
	Env       []string
	NodeHome  string
	// Mask lists user skill folders excluded by the session's project scope.
	Mask []string `json:",omitempty"`
}

// command starts the user shell with the owner's home so its startup files
// run, then applies the private profile before invoking the launcher.
func (spec launchSpec) command(dir string, profile []string) ([]string, []string) {
	return spec.invocation(profile, "acp", "--log-file", filepath.Join(dir, "agy.log"))
}

func (spec launchSpec) invocation(profile []string, args ...string) ([]string, []string) {
	if spec.Invocation == "" {
		argv := append([]string{spec.Binary}, spec.Args...)
		return append(argv, args...), profile
	}
	var exports strings.Builder
	// The owner's startup files run first, so they cannot replace the
	// session's own threshold either.
	for _, assignment := range append(slices.Clip(profile), spec.sessionEnvironment()...) {
		name, value, _ := strings.Cut(assignment, "=")
		exports.WriteString("export " + name + "=" + shellcmd.QuotePOSIX(filepath.ToSlash(value)) + "\n")
	}
	argv := []string{spec.Binary, "-ic", exports.String() + spec.Invocation, "persona"}
	return append(argv, args...), []string{"HOME=" + spec.Home}
}

// sessionEnvironment is the part of the launch environment the session sets
// for itself rather than forwards from the node.
func (spec launchSpec) sessionEnvironment() []string {
	var env []string
	for _, entry := range spec.Env {
		if strings.HasPrefix(entry, AutoCompactOverrideEnv+"=") {
			env = append(env, entry)
		}
	}
	return env
}

func hostEnvironment(home string, profile Profile) []string {
	names := []string{
		"PATH", "XDG_CONFIG_HOME", "XDG_RUNTIME_DIR", "XDG_STATE_HOME",
		"XDG_CACHE_HOME", "XDG_DATA_HOME", "DBUS_SESSION_BUS_ADDRESS",
	}
	if runtime.GOOS == "windows" {
		names = append(names, "SYSTEMROOT", "COMSPEC", "WINDIR", "TEMP", "TMP",
			"APPDATA", "LOCALAPPDATA", "USERPROFILE", "HOMEDRIVE", "HOMEPATH", "PATHEXT")
	}
	var env []string
	for _, name := range names {
		if value, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+value)
		}
	}
	if runtime.GOOS == "darwin" {
		env = append(env, darwinPath(home, os.Getenv("PATH")))
	}
	override := profile.CompactOverride
	if override == "" && profile.Window > 0 {
		override = strconv.FormatUint(uint64(profile.Window), 10)
	}
	if override != "" {
		env = append(env, AutoCompactOverrideEnv+"="+override)
	}
	return env
}

func darwinPath(home, path string) string {
	sep := string(os.PathListSeparator)
	return "PATH=" + strings.TrimPrefix(strings.Join([]string{path, filepath.Join(home, ".local", "bin"),
		filepath.Join(home, ".local", "share", "antigravity-cli", "bin")}, sep), sep)
}

// Process is a running ACP server. Its standard input and output carry the
// protocol; the controller owns it and ends it with Stop.
type Process struct {
	Profile    Profile
	in         io.WriteCloser
	out        io.ReadCloser
	id         string
	pid        int
	done       chan struct{}
	stop       func() error
	stderr     string
	stderrFrom int64
}

// StderrTail returns the final line written by this launch after the host exits.
func (p *Process) StderrTail() string {
	f, err := os.Open(p.stderr)
	if err != nil {
		return ""
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.Size() <= p.stderrFrom {
		return ""
	}
	const maxBytes = 512
	start := max(p.stderrFrom, info.Size()-maxBytes)
	var buf [maxBytes]byte
	n, _ := f.ReadAt(buf[:info.Size()-start], start)
	tail := string(buf[:n])
	if start > p.stderrFrom {
		_, tail, _ = strings.Cut(tail, "\n") // drop the line that may have been clipped
	}
	return textfmt.LastLines(strings.TrimSpace(tail), 1)
}

// Input carries protocol frames to the server.
func (p *Process) Input() io.WriteCloser { return p.in }

// Output carries the server's protocol frames.
func (p *Process) Output() io.ReadCloser { return p.out }

// Done closes when the server exits.
func (p *Process) Done() <-chan struct{} { return p.done }

// Stop closes the protocol pipes and ends the server and its children.
func (p *Process) Stop() error { return p.stop() }

// Start runs a new server for session in workspace. A server the session
// still has is stopped first: a profile or tool catalog change needs a new one.
func (m *Manager) Start(ctx context.Context, session, workspace string, launch Launch, binding *Binding, profile Profile) (*Process, error) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
		return nil, errUnsupported
	}
	if !hostID.MatchString(session) || !filepath.IsAbs(workspace) {
		return nil, errors.New("invalid Antigravity host ID or workspace")
	}
	defer m.lockHost("session:" + session)()
	id := m.sessionHost(session)
	defer m.lockHost(id)()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	previous := m.live[id]
	m.mu.Unlock()
	if previous != nil {
		_ = previous.Stop()
		<-previous.done
	}
	dir := filepath.Join(m.config.Root, id)
	if err := m.prepare(dir, workspace, launch, binding, profile); err != nil {
		return nil, err
	}
	stderr := filepath.Join(dir, "host.stderr")
	var stderrFrom int64
	if info, err := os.Stat(stderr); err == nil {
		stderrFrom = info.Size()
	}
	p, err := spawn(dir, m.config.Program)
	if err != nil {
		return nil, err
	}
	p.id, p.Profile = id, profile
	p.stderr, p.stderrFrom = stderr, stderrFrom
	if err := writeJSON(filepath.Join(dir, processRecord), record{PID: p.pid, Fingerprint: identify(p.pid)}); err != nil {
		_ = p.Stop()
		return nil, err
	}
	m.mu.Lock()
	m.live[id] = p
	m.mu.Unlock()
	go func() {
		<-p.done
		m.mu.Lock()
		if m.live[id] == p {
			delete(m.live, id)
		}
		m.mu.Unlock()
	}()
	return p, nil
}

// StopAll ends every server this manager started.
func (m *Manager) StopAll() {
	m.mu.Lock()
	live := make([]*Process, 0, len(m.live))
	for _, p := range m.live {
		live = append(live, p)
	}
	m.mu.Unlock()
	var wg sync.WaitGroup
	for _, p := range live {
		wg.Go(func() { _ = p.Stop() })
	}
	wg.Wait()
}

// stopGrace is how long a server may take to exit once its input ends.
const stopGrace = 3 * time.Second

func (m *Manager) lockHost(id string) func() {
	return m.locks.Lock(id)
}

func replaceBinding(dir string, binding Binding) error {
	path := filepath.Join(dir, "binding.json")
	var existing Binding
	if err := readJSON(path, &existing); err != nil {
		return err
	}
	if existing.SessionID != "" && existing.SessionID != binding.SessionID {
		return errors.New("Antigravity host belongs to a different session")
	}
	if existing == binding {
		return nil
	}
	return writeJSON(path, binding)
}

// processRecord names the running server for presence checks.
const processRecord = "acp-process.json"

type record struct {
	PID         int    `json:"pid"`
	Fingerprint string `json:"start_fingerprint"`
}

func (m *Manager) prepare(dir, workspace string, launch Launch, binding *Binding, profile Profile) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	m.dataMu.Lock()
	cfg := m.config
	if profile.NativeHistory {
		cfg.History = ""
	}
	config, err := prepareProfile(runtime.GOOS, dir, cfg)
	m.dataMu.Unlock()
	if err != nil {
		return err
	}
	if err := resetPersonaMCP(runtime.GOOS, dir); err != nil {
		return err
	}
	servers := map[string]any{}
	if binding != nil {
		if err := writeJSON(filepath.Join(dir, "binding.json"), binding); err != nil {
			return err
		}
		servers["persona"] = map[string]any{"command": m.config.Program, "args": []string{"node-agy-mcp", dir}}
	}
	if err := writeJSON(config, map[string]any{"mcpServers": servers}); err != nil {
		return err
	}
	if err := writeSettings(settingsPath(runtime.GOOS, dir), filepath.Join(m.config.Data, "settings.json"), profile, launch.SettingsOverlay); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "agy.log"), nil, 0o600); err != nil {
		return err
	}
	mask, err := m.skillMask(dir, workspace, profile)
	if err != nil {
		return err
	}
	return writeJSON(filepath.Join(dir, "launch.json"), launchSpec{
		Launch: launch, Workspace: workspace, Data: m.config.Data, Home: m.config.Home,
		Env: hostEnvironment(m.config.Home, profile), NodeHome: m.config.NodeHome, Mask: mask,
	})
}

// skillMask selects project-only skill discovery for assistant sessions.
// Linux mounts an empty directory over the listed folders. macOS uses
// a private HOME when the profile also needs to exclude ~/.agents.
func (m *Manager) skillMask(dir, workspace string, profile Profile) ([]string, error) {
	if !profile.Assistant || m.config.SkillMask == nil {
		return nil, nil
	}
	mask := m.config.SkillMask(m.config.Home, workspace)
	if len(mask) == 0 || runtime.GOOS != "linux" {
		return mask, nil
	}
	return mask, os.MkdirAll(emptySkills(dir), 0o500)
}

// emptySkills is the empty directory a masked skill folder shows.
func emptySkills(dir string) string { return filepath.Join(dir, "no-skills") }

// personaToolGrant allows every tool of the Persona server named in the
// server's mcp_config.json (Manager.prepare).
const personaToolGrant = "mcp(persona/*)"

// writeSettings gives the server the owner's settings with the session's
// permission policy: approvals go through Persona, as with the native preset
// that asks before edits and commands.
func writeSettings(path, owner string, profile Profile, overlays ...map[string]any) error {
	settings := map[string]any{}
	raw, err := os.ReadFile(owner)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if trimmed := strings.TrimSpace(string(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}))); trimmed != "" {
		if err := json.Unmarshal([]byte(trimmed), &settings); err != nil {
			return fmt.Errorf("read Antigravity settings: %w", err)
		}
	}
	for _, overlay := range overlays {
		for k, v := range overlay {
			settings[k] = v
		}
	}
	settings["agentMode"] = ""
	settings["toolPermission"] = "request-review"
	if profile.ReadOnly {
		settings["toolPermission"] = "strict"
	} else if profile.Bypass {
		if err := allowPermission(settings, personaToolGrant); err != nil {
			return err
		}
	}
	if preset := cmp.Or(profile.ContextPreset, agy.ContextWindowPreset(profile.Window)); preset != "" {
		settings["contextWindow"] = preset
	}
	return writeJSON(path, settings)
}

// allowPermission adds grant to the allow rules of settings, keeping the
// owner's rules and the rest of the permissions object.
func allowPermission(settings map[string]any, grant string) error {
	permissions, _ := settings["permissions"].(map[string]any)
	if permissions == nil {
		if value, set := settings["permissions"]; set && value != nil {
			return fmt.Errorf("read Antigravity settings: permissions is %T, not an object", value)
		}
		permissions = map[string]any{}
	}
	var allow []any
	switch rules := permissions["allow"].(type) {
	case nil:
	case []any:
		allow = rules
	default:
		return fmt.Errorf("read Antigravity settings: permissions.allow is %T, not a list", rules)
	}
	if !slices.Contains(allow, any(grant)) {
		allow = append(slices.Clip(allow), grant)
	}
	permissions["allow"] = allow
	settings["permissions"] = permissions
	return nil
}

func prepareProfile(platform, dir string, cfg Config) (string, error) {
	if platform == "linux" {
		private := privateData(dir)
		for _, folder := range []string{filepath.Join(private, "mcp"), sharedMount(dir), nativeData(cfg.Home)} {
			if err := os.MkdirAll(folder, 0o700); err != nil {
				return "", err
			}
		}
		if err := linkSharedData(private, sharedMount(dir), cfg.Data, cfg.History); err != nil {
			return "", err
		}
		if err := prepareMountFile(mcpConfig(cfg.Home), "{\"mcpServers\":{}}\n"); err != nil {
			return "", err
		}
		return filepath.Join(dir, "mcp_config.json"), nil
	}
	home := filepath.Join(dir, "home")
	profile := mcpConfig(home)
	for _, folder := range []string{
		filepath.Dir(profile), filepath.Join(home, "Library", "Application Support"), filepath.Join(home, ".local", "share"), filepath.Join(dir, "xdg"),
		filepath.Join(dir, "run"), filepath.Join(dir, "state"), filepath.Join(dir, "xdg-cache"), filepath.Join(dir, "xdg-data"),
	} {
		if err := os.MkdirAll(folder, 0o700); err != nil {
			return "", err
		}
	}
	if err := prepareDarwinData(home, cfg.Data, cfg.History); err != nil {
		return "", err
	}
	for _, name := range []string{".gitconfig", ".ssh", "Library/Keychains", ".local/share/antigravity-cli"} {
		if err := linkIfPresent(filepath.Join(home, name), filepath.Join(cfg.Home, name)); err != nil {
			return "", err
		}
	}
	if err := linkIfPresent(cliConfig(home), cliConfig(cfg.Home)); err != nil {
		return "", err
	}
	if err := linkIfPresent(filepath.Join(home, ".persona"), cfg.NodeHome); err != nil {
		return "", err
	}
	if err := unlinkDirectoryAlias(filepath.Join(home, "Library", "Application Support", "Antigravity")); err != nil {
		return "", err
	}
	if err := mapSignIn(cfg.Home, cfg.Config, home, filepath.Join(dir, "xdg")); err != nil {
		return "", err
	}
	if err := linkIfPresent(filepath.Join(dir, "xdg-data", "antigravity-cli"), filepath.Join(cfg.Home, ".local", "share", "antigravity-cli")); err != nil {
		return "", err
	}
	return profile, nil
}

const (
	oauthTokenFile     = "antigravity-oauth-token"
	unifiedTokenFile   = "antigravity-oauth-token-unified"
	installationIDFile = "installation_id"
)

// sharedData lists durable conversation entries. Account files are handled
// separately so they can never be linked into the managed history store.
// The conversation summaries file stays private: a
// CLI that starts while another process's conversation runs resumes that
// conversation as if it had been interrupted (agy issue 1884). Everything else
// in a server's data directory is its own too: settings, caches and state.
var sharedData = []string{"brain", "conversations", "annotations", "implicit", "presence",
	"conversation_summaries.db", "conversation_summaries.db-wal", "conversation_summaries.db-shm"}

const sharedDirs = 5 // the first entries of sharedData are directories

// conversationSummaries is the file whose shared copy makes one CLI resume
// another's conversations.
const conversationSummaries = "jetbox_summaries_proto.pb"

// privateData is a Linux server's own data directory, mounted over the CLI's.
func privateData(dir string) string { return filepath.Join(dir, "data") }

// sharedMount is where the shared data directory stays reachable in a Linux
// server's namespace.
func sharedMount(dir string) string { return filepath.Join(dir, "shared") }

// linkSharedData points account files at the shared mount and conversation
// files at their selected store. Persona resumes its conversations itself,
// so the CLI must start without a private summary from an earlier run.
func linkSharedData(private, mount, data, history string) error {
	historyRoot := data
	if history != "" {
		historyRoot = history
	}
	if err := os.MkdirAll(data, 0o700); err != nil {
		return err
	}
	for _, name := range sharedData[:sharedDirs] {
		if err := os.MkdirAll(filepath.Join(historyRoot, name), 0o700); err != nil {
			return err
		}
	}
	if err := linkAccountFiles(private, data, mount); err != nil {
		return err
	}
	target := mount
	if history != "" {
		target = history
	}
	for _, name := range sharedData {
		if err := link(filepath.Join(private, name), filepath.Join(target, name)); err != nil {
			return err
		}
	}
	summaries := filepath.Join(private, conversationSummaries)
	if info, err := os.Lstat(summaries); err == nil && info.IsDir() && info.Mode()&fs.ModeSymlink == 0 {
		return fmt.Errorf("Antigravity private data has its own %s", conversationSummaries)
	}
	if err := os.Remove(summaries); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// settingsPath is where a server's own settings live: in its private data
// directory on Linux, inside the private profile elsewhere.
func settingsPath(platform, dir string) string {
	if platform == "linux" {
		return filepath.Join(privateData(dir), "settings.json")
	}
	return filepath.Join(nativeData(filepath.Join(dir, "home")), "settings.json")
}

// accountDir is where the CLI keeps an account's configuration and data.
func accountDir(home string) string { return filepath.Join(home, ".gemini") }

func mcpConfig(home string) string {
	return filepath.Join(accountDir(home), "config", "mcp_config.json")
}

func cliConfig(home string) string { return filepath.Join(accountDir(home), "config", "config.json") }

func nativeData(home string) string { return filepath.Join(accountDir(home), "antigravity-cli") }

func prepareMountFile(path, initial string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("Antigravity mount point %s must be a regular file", path)
		}
		return nil
	}
	if err != nil {
		return err
	}
	_, err = io.WriteString(f, initial)
	return errors.Join(err, f.Close())
}

func prepareDarwinData(home, data, history string) error {
	if history == "" {
		history = data
	}
	profile := nativeData(home)
	// Share durable conversations and locks within the selected store, with private database
	// sidecars, caches and settings.
	if err := os.MkdirAll(profile, 0o700); err != nil {
		return err
	}
	for _, name := range []string{"brain", "conversations", "presence"} {
		src := filepath.Join(history, name)
		if err := os.MkdirAll(src, 0o700); err != nil {
			return err
		}
		if err := link(filepath.Join(profile, name), src); err != nil {
			return err
		}
	}
	if err := linkAccountFiles(profile, data, data); err != nil {
		return err
	}
	for _, name := range []string{"bin", "builtin"} {
		if err := linkIfPresent(filepath.Join(profile, name), filepath.Join(data, name)); err != nil {
			return err
		}
	}
	return nil
}

// syncSharedFile preserves a non-empty regular file left at hostPath by an
// atomic CLI write before hostPath is restored to a shared profile link.
func syncSharedFile(hostPath, target string, overwriteIfNewer bool) error {
	hostInfo, err := os.Lstat(hostPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	if hostInfo.Mode()&fs.ModeSymlink != 0 {
		return nil
	}
	if hostInfo.IsDir() {
		return fmt.Errorf("Antigravity private data has its own %s", filepath.Base(hostPath))
	}
	if !hostInfo.Mode().IsRegular() {
		return nil
	}

	writeTarget := target
	if info, lerr := os.Lstat(target); lerr == nil && info.Mode()&fs.ModeSymlink != 0 {
		if resolved, rerr := filepath.EvalSymlinks(target); rerr == nil {
			writeTarget = resolved
		} else if linkTarget, rerr := os.Readlink(target); rerr == nil {
			if !filepath.IsAbs(linkTarget) {
				linkTarget = filepath.Join(filepath.Dir(target), linkTarget)
			}
			writeTarget = linkTarget
		}
	}

	targetDir := filepath.Dir(writeTarget)
	if err := os.MkdirAll(targetDir, 0o700); err != nil {
		return err
	}
	unlock, err := managerconf.LockDir(targetDir)
	if err != nil {
		return err
	}
	defer unlock()

	hostInfo, err = os.Lstat(hostPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	if hostInfo.Mode()&fs.ModeSymlink != 0 || !hostInfo.Mode().IsRegular() {
		return nil
	}
	raw, err := os.ReadFile(hostPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}

	targetInfo, err := os.Stat(writeTarget)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err == nil {
		if targetInfo.IsDir() {
			return fmt.Errorf("Antigravity shared data %s is a directory", target)
		}
		if os.SameFile(hostInfo, targetInfo) {
			return nil
		}
		existing, rerr := os.ReadFile(writeTarget)
		if rerr != nil && !errors.Is(rerr, fs.ErrNotExist) {
			return rerr
		}
		if len(bytes.TrimSpace(existing)) > 0 {
			if !overwriteIfNewer || bytes.Equal(raw, existing) || hostInfo.ModTime().Before(targetInfo.ModTime()) {
				return nil
			}
		}
	}

	if err := managerconf.WriteFileAtomic(writeTarget, raw, 0o600); err != nil {
		return err
	}
	_ = os.Chtimes(writeTarget, hostInfo.ModTime(), hostInfo.ModTime())
	return nil
}

func linkIfPresent(path, source string) error {
	if _, err := os.Stat(source); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			if info, lerr := os.Lstat(path); lerr == nil && info.Mode()&fs.ModeSymlink != 0 {
				if rerr := os.Remove(path); rerr != nil && !errors.Is(rerr, fs.ErrNotExist) {
					return rerr
				}
			}
			return nil
		}
		return err
	}
	return link(path, source)
}

func link(name, target string) error {
	return createLink(name, target)
}

func writeJSON(path string, value any) error {
	body, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return managerconf.WriteFileAtomic(path, body, 0o600)
}

func readJSON(path string, value any) error {
	body, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(body, value)
}

// MCP reads a protected binding and the node socket root for the scoped gateway.
func MCP(dir string) (Binding, string, error) {
	var binding Binding
	var launch launchSpec
	if err := readJSON(filepath.Join(dir, "binding.json"), &binding); err != nil {
		return binding, "", err
	}
	if binding.SessionID == "" || binding.Ticket == "" {
		return binding, "", errUnbound
	}
	if err := readJSON(filepath.Join(dir, "launch.json"), &launch); err != nil {
		return binding, "", err
	}
	return binding, launch.NodeHome, nil
}
