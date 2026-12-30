package update

import (
	"context"
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
)

// SplitEnv set to 0 keeps on personad what would run a program of its own in its place: the hub's and the built-in
// manager's systemd units that hub setup and manager install --builtin write (which then keep it), the hub image's
// supervisor, and the node of the hub's computer. The launchd agents those two
// write on a Mac keep it too; an agent that ran personad before stays on it either way.
const SplitEnv = "PERSONA_SPLIT_PROGRAMS"

// SplitOff says SplitEnv is 0 in this process's environment.
func SplitOff() bool { return strings.TrimSpace(identity.Getenv(SplitEnv)) == "0" }

// ProgramBeside is the program name in bin's directory, with bin's extension (persona-hub.exe beside personad.exe).
func ProgramBeside(bin, name string) string {
	return filepath.Join(filepath.Dir(bin), name+filepath.Ext(bin))
}

// BuildOf is what the executable at path says to `version -v`: its version, channel and build number.
func BuildOf(ctx context.Context, path string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "version", "-v")
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// SplitBeside checks a managed sibling against its role receipt. Legacy siblings
// share the same build, including channel and build number.
func SplitBeside(ctx context.Context, bin, name string, version func(context.Context, string) (string, error)) (path, note string) {
	p := ProgramBeside(bin, name)
	role := strings.TrimPrefix(name, "persona-")
	if name == nodeproto.ProgramPersonad {
		role = "node"
	}
	if managed, err := ManagedBeside(ctx, bin, role, name); err != nil {
		return "", err.Error()
	} else if managed != "" {
		return managed, ""
	}
	if fi, err := os.Stat(p); err != nil || fi.IsDir() {
		return "", ""
	}
	if version == nil {
		if role == "node" {
			if err := CheckProgram(p, runtime.GOOS, runtime.GOARCH, name); err != nil {
				return "", fmt.Sprintf("%s: %v", p, err)
			}
		}
		version = BuildOf
	}
	theirs, err := version(ctx, p)
	if err != nil {
		return "", fmt.Sprintf("%s does not run (%v)", p, err)
	}
	mine, err := version(ctx, bin)
	switch {
	case err != nil:
		return "", fmt.Sprintf("%s version -v failed (%v)", bin, err)
	case theirs == "" || theirs != mine:
		return "", fmt.Sprintf("%s is another build (%q, %s %q)", p, firstLine(theirs), filepath.Base(bin), firstLine(mine))
	}
	return p, ""
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}

// CheckProgram verifies the Go command and platform without running the file.
func CheckProgram(path, goos, goarch, program string) error {
	info, err := buildinfo.ReadFile(path)
	if err != nil {
		return fmt.Errorf("not a Go executable: %w", err)
	}
	var builtOS, builtArch string
	for _, s := range info.Settings {
		switch s.Key {
		case "GOOS":
			builtOS = s.Value
		case "GOARCH":
			builtArch = s.Value
		}
	}
	if builtOS != goos || builtArch != goarch {
		return fmt.Errorf("built for %s/%s, not %s/%s", builtOS, builtArch, goos, goarch)
	}
	if !strings.HasSuffix(info.Path, "/cmd/"+program) { // the main package: server/cmd/personad, persona-node or persona-link
		return fmt.Errorf("it is %s, not %s", info.Path, program)
	}
	return nil
}

// SourceRole is the executor's receipt for one installed program. InputKey
// identifies its inputs. FileSHA256 identifies the locally signed executable.
type SourceRole struct {
	InputKey   string `json:"input_key"`
	Version    string `json:"version"`
	FileSHA256 string `json:"file_sha256"`
	Path       string `json:"path"`
}

type SourceGeneration struct {
	Platform string                `json:"platform"`
	Roles    map[string]SourceRole `json:"roles"`
}

// SourceState reads only the installation owner's receipt. A missing file denotes
// a legacy installation. A damaged receipt never authorizes legacy selection.
type SourceState struct {
	Active  SourceGeneration `json:"active"`
	Pending *struct {
		Candidate SourceGeneration `json:"candidate"`
	} `json:"pending"`
}

func ReadSourceState(root string) (*SourceState, error) {
	data, err := os.ReadFile(filepath.Join(root, "releases", "hub", "source-state.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var state SourceState
	if err := json.Unmarshal(data, &state); err != nil {
		return nil, err
	}
	return &state, nil
}

var roleKey = lazyre.New(`^[0-9a-f]{64}$`)

// Program returns the role selected for this platform and executable.
func (g SourceGeneration) Program(root, role, goos, arch, program string) SourceRole {
	r, ok := g.Roles[role]
	if !ok || g.Platform != goos+"-"+arch || !roleKey.MatchString(r.InputKey) || r.Version != r.InputKey || !roleKey.MatchString(r.FileSHA256) {
		return SourceRole{}
	}
	if !filepath.IsAbs(r.Path) {
		r.Path = filepath.Join(root, r.Path)
	}
	if goos == "windows" {
		program += ".exe"
	}
	if r.Path != filepath.Join(root, "bin", program) {
		return SourceRole{}
	}
	return r
}

// Verify checks the installed bytes and command before execution or transfer.
func (r SourceRole) Verify(goos, arch, program string) error {
	f, err := os.Open(r.Path)
	if err != nil {
		return err
	}
	defer f.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, f); err != nil {
		return err
	}
	if fmt.Sprintf("%x", hash.Sum(nil)) != r.FileSHA256 {
		return fmt.Errorf("%s does not match the installed digest", r.Path)
	}
	return CheckProgram(r.Path, goos, arch, program)
}

// ManagedBeside selects the installed role by file identity, including during
// activation when only some of the candidate files have been exchanged.
func ManagedBeside(ctx context.Context, self, role, name string) (string, error) {
	root := filepath.Dir(filepath.Dir(self))
	state, err := ReadSourceState(root)
	if err != nil || state == nil {
		return "", err
	}
	generations := []SourceGeneration{state.Active}
	if state.Pending != nil {
		generations = append(generations, state.Pending.Candidate)
	}
	for _, g := range generations {
		r := g.Program(root, role, runtime.GOOS, runtime.GOARCH, name)
		if r.Path == "" || r.Verify(runtime.GOOS, runtime.GOARCH, name) != nil {
			continue
		}
		v, err := BuildOf(ctx, r.Path)
		if err != nil {
			return "", err
		}
		if firstLine(v) == r.InputKey {
			return r.Path, nil
		}
	}
	if filepath.Base(self) == nodeproto.ProgramPersonad+filepath.Ext(self) {
		// A combined installation adopts roles individually. Unconverted
		// commands, including its own node, stay on personad.
		if _, adopted := state.Active.Roles[role]; !adopted || state.Active.Program(root, role, runtime.GOOS, runtime.GOARCH, nodeproto.ProgramPersonad).Path == self {
			return "", nil
		}
	}
	return "", fmt.Errorf("no verified %s role beside %s", name, self)
}

// NodeBeside chooses a verified sibling for both direct commands and local stdio.
// Legacy split installs ship their programs as one build.
func NodeBeside(ctx context.Context, self string, version func(context.Context, string) (string, error)) (string, string) {
	var notes []string
	programs := []string{nodeproto.ProgramPersonaNode, nodeproto.ProgramPersonad}
	if SplitOff() {
		programs = programs[1:]
	}
	for _, name := range programs {
		path := ProgramBeside(self, name)
		if path == self || name == nodeproto.ProgramPersonad && filepath.Base(self) == compat.DaemonBinary+filepath.Ext(self) {
			break
		}
		if p, note := SplitBeside(ctx, self, name, version); p != "" {
			return p, strings.Join(notes, "; ")
		} else if note != "" {
			notes = append(notes, note)
		}
	}
	return "", strings.Join(notes, "; ")
}
