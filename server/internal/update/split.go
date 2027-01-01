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
	return probeBuild(ctx, path, nil)
}

func probeBuild(ctx context.Context, path string, file *os.File) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "version", "-v")
	if file != nil {
		if err := BindProgram(cmd, file); err != nil {
			return "", err
		}
	}
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}

// SplitBeside checks a managed sibling against its role receipt. Legacy siblings
// share the same build, including channel and build number.
func SplitBeside(ctx context.Context, bin, name string, version func(context.Context, string) (string, error)) (path, note string) {
	f, note := OpenBeside(ctx, bin, name, version)
	if f == nil {
		return "", note
	}
	defer f.Close()
	if err := CheckPath(f); err != nil {
		return "", err.Error()
	}
	return f.Name(), note
}

// OpenBeside returns the verified sibling for one launch. The caller closes it after Start.
func OpenBeside(ctx context.Context, bin, name string, version func(context.Context, string) (string, error)) (*os.File, string) {
	role := strings.TrimPrefix(name, "persona-")
	if name == nodeproto.ProgramPersonad {
		role = "node"
	}
	f, managed, err := ManagedBeside(ctx, bin, role, name)
	if err != nil {
		return nil, err.Error()
	}
	if managed {
		return f, ""
	}
	p := ProgramBeside(bin, name)
	f, err = os.Open(p)
	if err != nil {
		return nil, ""
	}
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() {
		f.Close()
		return nil, ""
	}
	var theirs string
	if version != nil {
		theirs, err = version(ctx, p)
	} else {
		err = CheckProgramFile(f, runtime.GOOS, runtime.GOARCH, name)
		if err == nil {
			theirs, err = probeBuild(ctx, f.Name(), f)
		}
		version = BuildOf
	}
	if err != nil {
		f.Close()
		return nil, fmt.Sprintf("%s does not run (%v)", p, err)
	}
	mine, err := version(ctx, bin)
	if err == nil && theirs != "" && theirs == mine {
		return f, ""
	}
	f.Close()
	if err != nil {
		return nil, fmt.Sprintf("%s version -v failed (%v)", bin, err)
	}
	return nil, fmt.Sprintf("%s is another build (%q, %s %q)", p, firstLine(theirs), filepath.Base(bin), firstLine(mine))
}

// ExecPath pins Linux exec to the checked descriptor across a concurrent rename.
// On systems with pathname execution, reject a superseded file before launch.
func ExecPath(f *os.File) (string, error) {
	if runtime.GOOS == "linux" {
		return fmt.Sprintf("/proc/self/fd/%d", f.Fd()), nil
	}
	return f.Name(), CheckPath(f)
}

// BindProgram carries the verified executable into the child without changing argv[0].
func BindProgram(cmd *exec.Cmd, f *os.File) error {
	if err := CheckPath(f); err != nil {
		return err
	}
	if runtime.GOOS == "linux" {
		cmd.Path = fmt.Sprintf("/proc/self/fd/%d", 3+len(cmd.ExtraFiles))
		cmd.ExtraFiles = append(cmd.ExtraFiles, f)
	}
	return nil
}

// CheckPath refuses a pathname that no longer names the selected file.
func CheckPath(f *os.File) error {
	opened, err := f.Stat()
	if err != nil {
		return err
	}
	current, err := os.Stat(f.Name())
	if err != nil {
		return err
	}
	if !os.SameFile(opened, current) {
		return fmt.Errorf("executable changed: %s", f.Name())
	}
	return nil
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}

// CheckProgram verifies the Go command and platform without running the file.
func CheckProgram(path, goos, goarch, program string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return CheckProgramFile(f, goos, goarch, program)
}

// CheckProgramFile validates the command and platform on the open file.
func CheckProgramFile(f *os.File, goos, goarch, program string) error {
	info, err := buildinfo.Read(f)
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
	Platform string                           `json:"platform"`
	Roles    map[string]SourceRole            `json:"roles"`
	Packages map[string]map[string]SourceRole `json:"packages"`
}

// SourceState is the installation owner's receipt for independently built roles.
// A missing receipt leaves their build pairing unknown.
type SourceState struct {
	Epoch   uint64           `json:"epoch"`
	Active  SourceGeneration `json:"active"`
	Pending *struct {
		Epoch           uint64                 `json:"epoch"`
		Phase           string                 `json:"phase"`
		Child           bool                   `json:"child"`
		Changed         []string               `json:"changed"`
		HandoverBy      int64                  `json:"handover_by"`
		LocalNode       string                 `json:"local_node"`
		ManagerDrain    *ManagerBinding        `json:"manager_drain"`
		ManagerRelease  *ManagerBinding        `json:"manager_release"`
		ResidentSettled bool                   `json:"resident_settled"`
		ManagerWatch    string                 `json:"manager_watch"`
		ManagerPeers    map[string]ManagerPeer `json:"manager_peers"`
		Resident        struct {
			UID     string `json:"uid"`
			Version string `json:"version"`
		} `json:"resident"`
		Candidate SourceGeneration `json:"candidate"`
	} `json:"pending"`
}

// ManagerBinding pins a source transaction to a resident and its connection
// to the Manager. A resumed transport preserves the same pair.
type ManagerBinding struct {
	Resident   string `json:"resident_generation"`
	Connection string `json:"manager_connection"`
	Version    string `json:"version,omitempty"`
}

// ManagerPeer is the publisher's pin for one attached resident. Release is
// scoped to a connection, including when the predecessor returns.
type ManagerPeer struct {
	UID     string          `json:"machine_uid"`
	Pin     *ManagerBinding `json:"manager_drain,omitempty"`
	Release *ManagerBinding `json:"manager_release,omitempty"`
	Settled bool            `json:"settled,omitempty"`
}

// ManagerWindow is the slice of the source receipt a remote resident can see.
// Only the Hub reads the installation receipt. Manager forwards it unchanged.
type ManagerWindow struct {
	Machine string `json:"machine_id"`
	Epoch   uint64 `json:"epoch"`
	Phase   string `json:"phase"`
	ManagerPeer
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

// IsSourceRoleVersion identifies the input key stamped by the source publisher.
// Bundled releases use a shared version stamp instead.
func IsSourceRoleVersion(version string) bool { return roleKey.MatchString(version) }

func (r SourceRole) valid() bool {
	return IsSourceRoleVersion(r.Version) && r.Version == r.InputKey && roleKey.MatchString(r.FileSHA256)
}

// NodePackage selects the installed node on its own platform, or the executor's
// package for the exact platform and resident command.
func (g SourceGeneration) NodePackage(root, goos, arch, program string) SourceRole {
	if local := g.Program(root, "node", goos, arch, program); local.Path != "" {
		return local
	}
	r := g.Packages[goos+"-"+arch][program]
	if !r.valid() || !filepath.IsLocal(r.Path) {
		return SourceRole{}
	}
	r.Path = filepath.Join(root, r.Path)
	return r
}

// Program returns the role selected for this platform and executable.
func (g SourceGeneration) Program(root, role, goos, arch, program string) SourceRole {
	r := g.Roles[role]
	if g.Platform != goos+"-"+arch || !r.valid() {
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

// Open verifies bytes and Go identity on the same handle the caller will use.
func (r SourceRole) Open(goos, arch, program string) (*os.File, error) {
	f, err := os.Open(r.Path)
	if err != nil {
		return nil, err
	}
	hash := sha256.New()
	if _, err = io.Copy(hash, f); err == nil && fmt.Sprintf("%x", hash.Sum(nil)) != r.FileSHA256 {
		err = fmt.Errorf("%s does not match the installed digest", r.Path)
	}
	if err == nil {
		err = CheckProgramFile(f, goos, arch, program)
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// ManagedBeside distinguishes unconverted commands from unmanaged installs.
// Only an absent receipt permits legacy version matching.
func ManagedBeside(ctx context.Context, self, role, name string) (file *os.File, managed bool, err error) {
	root := filepath.Dir(filepath.Dir(self))
	state, err := ReadSourceState(root)
	if err != nil || state == nil {
		return nil, false, err
	}
	generations := []SourceGeneration{state.Active}
	if state.Pending != nil {
		generations = append(generations, state.Pending.Candidate)
	}
	for _, g := range generations {
		r := g.Program(root, role, runtime.GOOS, runtime.GOARCH, name)
		if r.Path == "" {
			continue
		}
		f, err := r.Open(runtime.GOOS, runtime.GOARCH, name)
		if err != nil {
			continue
		}
		v, err := probeBuild(ctx, f.Name(), f)
		if err == nil && firstLine(v) == r.InputKey {
			return f, true, nil
		}
		f.Close()
	}
	if filepath.Base(self) == nodeproto.ProgramPersonad+filepath.Ext(self) {
		if _, adopted := state.Active.Roles[role]; !adopted || state.Active.Program(root, role, runtime.GOOS, runtime.GOARCH, nodeproto.ProgramPersonad).Path == self {
			return nil, true, nil
		}
	}
	return nil, true, fmt.Errorf("no verified %s role beside %s", name, self)
}

// NodeBeside chooses a verified sibling for both direct commands and local stdio.
// Legacy split installs ship their programs as one build.
func NodeBeside(ctx context.Context, self string, version func(context.Context, string) (string, error)) (*os.File, string) {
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
		if p, note := OpenBeside(ctx, self, name, version); p != nil {
			return p, strings.Join(notes, "; ")
		} else if note != "" {
			notes = append(notes, note)
		}
	}
	return nil, strings.Join(notes, "; ")
}
