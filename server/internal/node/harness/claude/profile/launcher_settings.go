package profile

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/launchpolicy"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/shellcmd"
)

// MergeLauncherSettings writes the launcher's settings (own: what its alias passes) merged with ours, and says where.
// Written again on every start: the launcher's file may have changed. 0600: it holds the launcher's token.
func MergeLauncherSettings(stateDir, home, launcher, own, ours, cwd string) (string, error) {
	theirs, err := ReadLauncherSettings(own, cwd, home)
	if err != nil {
		return "", err
	}
	b, err := os.ReadFile(ours)
	if err != nil {
		return "", err
	}
	var mine map[string]any
	if err := json.Unmarshal(b, &mine); err != nil {
		return "", err
	}
	out, err := json.MarshalIndent(MergeSettings(theirs, mine), "", "  ")
	if err != nil {
		return "", err
	}
	return WriteLaunchSettings(stateDir, launcher+"-"+filepath.Base(ours), out)
}

type ManagedSettings struct {
	StateDir, Launcher, BaseFile  string
	Env                           map[string]string
	UserNoProxy                   map[string]string
	MergeNoProxy, ProfileSelected bool
	HostEnv                       []string
}

// MergeManagedSettings writes ours with the managed launcher's env on top and says where (see WriteLaunchSettings). ours
// "": the env alone, for a start whose hooks go in a plugin (hooksplugin.go).
func MergeManagedSettings(in ManagedSettings) (string, error) {
	mine := map[string]any{}
	name := in.Launcher + "-env-settings.json"
	if in.BaseFile != "" {
		name = in.Launcher + "-" + filepath.Base(in.BaseFile)
		b, err := os.ReadFile(in.BaseFile)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			// Not written yet (the node writes it as it starts serving; a test's node never does): the launcher's env
			// alone, rather than no settings with the gateway at all (#1364).
		case err != nil:
			return "", err
		default:
			if err := json.Unmarshal(b, &mine); err != nil {
				return "", err
			}
			if mine == nil { // the file says null
				mine = map[string]any{}
			}
		}
	}
	env := map[string]any{}
	if cur, ok := mine["env"].(map[string]any); ok {
		for k, v := range cur {
			env[k] = v
		}
	}
	for k, v := range in.Env {
		env[k] = v
	}
	// A provider that follows the computer's proxy adds its bypass list to each spelling the user's settings env sets
	// (which Claude Code applies over the environment), pinned here. A spelling they leave alone is the launch
	// environment's, which `personad launch` fills from the shell, else the user's other spelling (withInheritedNoProxy),
	// and which a pinned one here would replace (#6238). Any other list is pinned as it is.
	user := in.UserNoProxy
	if ours, _ := env["NO_PROXY"].(string); in.MergeNoProxy && ours != "" {
		for _, k := range []string{"NO_PROXY", "no_proxy"} {
			if theirs := user[k]; theirs != "" {
				env[k] = shellcmd.MergeNoProxy(ours, theirs)
			} else {
				delete(env, k)
			}
		}
	}
	if in.ProfileSelected {
		// Config selection precedes settings load. The caller supplies the real
		// profile; do not turn that selection into a settings.env override.
		delete(env, "CLAUDE_CONFIG_DIR")
	}
	if err := launchpolicy.PinProxy(in.StateDir, in.Launcher, env, user, in.HostEnv); err != nil {
		return "", err
	}
	mine["env"] = env
	mine["enableArtifact"] = false // artifactsOff: a gateway cannot carry them
	// A managed launcher brings its own gateway key, so the computer's user-global apiKeyHelper (~/.claude/settings.json)
	// can only authenticate it against the wrong gateway: Claude Code runs the helper and sends its token in the other
	// auth header, and the launcher's gateway answers 401. An empty string disables the helper for this start.
	mine["apiKeyHelper"] = ""
	out, err := json.MarshalIndent(mine, "", "  ")
	if err != nil {
		return "", err
	}
	return WriteLaunchSettings(in.StateDir, name, out)
}

// UserSettingsEnv is the env of the user's settings.json, in the Claude config directory the launcher's claude uses
// (env's CLAUDE_CONFIG_DIR, else the legacy default): what Claude Code applies over the environment it starts with. nil when
// there is none.
func UserSettingsEnv(home, dir string, env map[string]any) map[string]any {
	if d, ok := env["CLAUDE_CONFIG_DIR"].(string); ok && d != "" {
		dir = proto.ExpandHome(d, home)
	}
	b, err := os.ReadFile(filepath.Join(dir, "settings.json"))
	if err != nil {
		return nil
	}
	var user struct {
		Env map[string]any `json:"env"`
	}
	if json.Unmarshal(b, &user) != nil {
		return nil
	}
	return user.Env
}

// WriteLaunchSettings stores a launcher's merged settings under n.dir as name and returns the path. A temporary file of its
// own: two starts of the same launcher at once must not rename each other's away.
func WriteLaunchSettings(dir, name string, out []byte) (string, error) {
	d := filepath.Join(dir, "launcher-settings")
	if err := os.MkdirAll(d, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(d, name)
	tmp, err := os.CreateTemp(d, "."+name+"-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(out); err != nil {
		tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	return path, os.Rename(tmp.Name(), path)
}

// ReadLauncherSettings reads what an alias passes as --settings: a file (~ and $HOME are the home, a relative path
// is from cwd) or, as Claude Code also takes it, the JSON itself.
func ReadLauncherSettings(arg, cwd, home string) (map[string]any, error) {
	s := strings.TrimSpace(arg)
	var b []byte
	if strings.HasPrefix(s, "{") {
		b = []byte(s)
	} else {
		path := shellPath(s, home)
		if !filepath.IsAbs(path) {
			path = filepath.Join(cwd, path)
		}
		var err error
		if b, err = os.ReadFile(path); err != nil {
			return nil, err
		}
	}
	var v map[string]any
	if err := json.Unmarshal(b, &v); err != nil {
		return nil, errors.New("not a JSON object")
	}
	if v == nil {
		v = map[string]any{}
	}
	return v, nil
}

// shellPath is a path from an alias's words (they come unexpanded) as the shell would read ~ and $HOME in it.
func shellPath(p, home string) string {
	for _, h := range []string{"${HOME}", "$HOME"} {
		if p == h || strings.HasPrefix(p, h+"/") {
			p = "~" + p[len(h):]
			break
		}
	}
	return proto.ExpandHome(p, home)
}

// MergeSettings is the launcher's settings (theirs) with ours on top: for each hook event our hooks after its
// own, so both run; any other key of ours (there is none today) in place of its.
func MergeSettings(theirs, mine map[string]any) map[string]any {
	out := make(map[string]any, len(theirs)+len(mine))
	for k, v := range theirs {
		out[k] = v
	}
	for k, v := range mine {
		ourHooks, ok := v.(map[string]any)
		if k != "hooks" || !ok {
			out[k] = v
			continue
		}
		hooks := map[string]any{}
		if theirHooks, ok := theirs["hooks"].(map[string]any); ok {
			for event, list := range theirHooks {
				hooks[event] = list
			}
		}
		for event, list := range ourHooks {
			prev, _ := hooks[event].([]any)
			add, _ := list.([]any)
			hooks[event] = append(append([]any{}, prev...), add...)
		}
		out["hooks"] = hooks
	}
	return out
}
