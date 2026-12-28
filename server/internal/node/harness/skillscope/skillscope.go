// Package skillscope decides which skills the CLI of an assistant conversation loads, whatever harness runs it.
//
// Every CLI loads skills from the conversation's directory (the project, where Persona puts its own) and from folders
// of the user's own (~/.agents/skills, the CLI's own user folder). The user's are execution-time skills the
// conversations that only plan and delegate never use, and their descriptions ride along in every request. A Scope
// says whether those stay (Inherit, the default: the CLI decides as before) or go (Project). Each harness turns
// Project into what its own CLI understands through its Adapter, registered on its harness profile: a per-skill
// switch, a launch flag, or a folder hidden from the process. An Adapter says how completely it can (Coverage), and
// a harness without one is Unsupported: its CLI keeps its own discovery.
package skillscope

import (
	"bufio"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

// EnvScope names the node service's environment variable that sets the Scope of the assistant's conversations:
// "project", or "inherit" (the default, also for an empty or unknown value).
const EnvScope = "PERSONA_NODE_ASSISTANT_SKILLS"

// Scope is which skills a conversation's CLI loads.
type Scope string

const (
	// Inherit leaves the CLI's own skill discovery as it is.
	Inherit Scope = "inherit"
	// Project keeps the conversation directory's skills (Persona's own among them) and drops the user's own folders.
	Project Scope = "project"
)

// Parse reads a Scope: Project for "project" in any case, Inherit for anything else.
func Parse(value string) Scope {
	if strings.EqualFold(strings.TrimSpace(value), string(Project)) {
		return Project
	}
	return Inherit
}

// FromEnv is the Scope EnvScope sets; getenv nil reads none.
func FromEnv(getenv func(string) string) Scope {
	if getenv == nil {
		return Inherit
	}
	return Parse(getenv(EnvScope))
}

// Coverage is how completely a launch confines the user's skill folders.
type Coverage string

const (
	// Full: every user skill folder the CLI reads is confined.
	Full Coverage = "full"
	// Unsupported: nothing is confined; the CLI keeps its own discovery (Launch.Reason says why).
	Unsupported Coverage = "unsupported"
)

// Layout is where one launch's CLI looks. The caller resolves it, so an adapter reads no environment of its own.
type Layout struct {
	// Home is the home directory the CLI resolves ~ against.
	Home string
	// Cwd is the conversation's directory: its skills are the project's.
	Cwd string
	// ConfigDir is the CLI's own configuration directory for this launch, "" for the one Getenv or Home gives.
	ConfigDir string
	// OS is the platform the CLI runs on (runtime.GOOS).
	OS string
	// Getenv reads the environment the CLI inherits; nil for an empty one.
	Getenv func(string) string
}

func (l Layout) getenv(name string) string {
	if l.Getenv == nil {
		return ""
	}
	return l.Getenv(name)
}

// Launch is what a launch adds so its CLI loads the Scope's skills. The zero Launch changes nothing.
type Launch struct {
	Coverage Coverage
	// Reason says what an Unsupported launch leaves, or what a Full one rests on.
	Reason string
	// Args are flags the CLI is started with.
	Args []string
	// Off are skill names to switch off in the CLI's own settings (SwitchOff).
	Off []string
	// Mask lists skill folders that must be hidden from the CLI process.
	Mask []string
}

// Adapter turns Project into one harness's launch for l.
type Adapter func(l Layout) Launch

// Plan is the launch scope needs on the harness adapter serves: nothing for Inherit, Unsupported without an adapter.
func Plan(adapter Adapter, scope Scope, l Layout) Launch {
	switch {
	case scope != Project:
		return Launch{}
	case adapter == nil:
		return Launch{Coverage: Unsupported, Reason: "the harness has no skill scope adapter; its CLI keeps its own skill discovery"}
	}
	return adapter(l)
}

// ForAssistant is Plan for an assistant conversation: the Scope EnvScope sets in l's environment.
func ForAssistant(adapter Adapter, l Layout) Launch { return Plan(adapter, FromEnv(l.Getenv), l) }

// AgyMask is what an agy assistant conversation's server hides of the user's skill folders under the node's scope:
// the injection agyhost takes (it imports no other harness package).
func AgyMask(home, workspace string) []string {
	return ForAssistant(Agy, Layout{Home: home, Cwd: workspace, OS: runtime.GOOS, Getenv: os.Getenv}).Mask
}

// SwitchOff is a settings skillOverrides object (overrides, nil or not an object for none) with every name "off".
func SwitchOff(overrides any, names ...string) map[string]any {
	return override(overrides, "off", names)
}

// Names are those that root's skills answer to, and a switch may use: what each declares, and its folder's.
func Names(root string) []string { return names(skillsIn(root)) }

// InPlugin is overrides for a conversation that has root's skills from a plugin: the copies Claude Code may also find
// in root stay in the owner's slash menu, and the model is told of each skill once. A plugin's take no switch.
func InPlugin(overrides any, root string) map[string]any {
	return override(overrides, "user-invocable-only", Names(root))
}

func override(overrides any, state string, names []string) map[string]any {
	out, _ := overrides.(map[string]any)
	if out == nil {
		out = make(map[string]any, len(names))
	}
	for _, name := range names {
		out[name] = state
	}
	return out
}

// skill is one skill folder: its directory's name, the name its SKILL.md declares, and the SKILL.md's real path.
type skill struct{ dir, name, path string }

// skillsIn lists the skills directly below roots: each folder not hidden that holds a SKILL.md. A missing or
// unreadable root has none.
func skillsIn(roots ...string) []skill {
	var out []skill
	for _, root := range roots {
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".") {
				continue
			}
			file := filepath.Join(root, e.Name(), "SKILL.md")
			if st, err := os.Stat(file); err != nil || !st.Mode().IsRegular() {
				continue
			}
			out = append(out, skill{dir: e.Name(), name: declaredName(file), path: realPath(file)})
		}
	}
	return out
}

// declaredName is the name field of a SKILL.md's frontmatter (its first 16 KiB), "" when it has none.
func declaredName(file string) string {
	f, err := os.Open(file)
	if err != nil {
		return ""
	}
	defer f.Close()
	sc := bufio.NewScanner(io.LimitReader(f, 16<<10))
	if !sc.Scan() || strings.TrimSpace(sc.Text()) != "---" {
		return ""
	}
	for sc.Scan() {
		line := sc.Text()
		if strings.TrimSpace(line) == "---" {
			return ""
		}
		if value, ok := strings.CutPrefix(line, "name:"); ok {
			return strings.Trim(strings.TrimSpace(value), `"'`)
		}
	}
	return ""
}

// names are every name the skills answer to: the declared one and the folder's.
func names(skills []skill) []string {
	var out []string
	for _, s := range skills {
		for _, n := range []string{s.name, s.dir} {
			if n != "" && !slices.Contains(out, n) {
				out = append(out, n)
			}
		}
	}
	return out
}

// within: path is dir or below it, both compared by their real paths.
func within(dir, path string) bool {
	if dir == "" || path == "" {
		return false
	}
	rel, err := filepath.Rel(realPath(dir), realPath(path))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func realPath(p string) string {
	if real, err := filepath.EvalSymlinks(p); err == nil {
		return real
	}
	return p
}
