// Package conditions samples owner-authorized, read-only observations.
package conditions

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/conditioneval"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/osproc"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type probeNotConfiguredError struct{}

func (probeNotConfiguredError) Error() string { return "probe is not configured on this node" }

func (probeNotConfiguredError) WireError() (string, json.RawMessage) {
	return nodeproto.CodeProbeNotConfigured, nil
}

const sampleLimit = 128 << 10

// Per-watch arguments the manager may append to a configured command (nodeproto.ConditionArgs): a few words, each
// bounded, none of which can pass for an option or carry a control character.
const (
	maxArgs     = 8
	maxArgBytes = 512
)

type Dependencies struct {
	Environment func(string) string
	Run         func(context.Context, []string) (int, string, error)
	Process     func(int) (bool, string)
}

type Domain struct {
	d        Dependencies
	commands map[string][]string
}

func New(d Dependencies) *Domain {
	if d.Environment == nil {
		d.Environment = os.Getenv
	}
	if d.Run == nil {
		d.Run = run
	}
	if d.Process == nil {
		d.Process = process
	}
	commands := make(map[string][]string)
	if err := json.Unmarshal([]byte(d.Environment("PERSONA_WATCH_COMMANDS")), &commands); err != nil {
		commands = nil
	}
	return &Domain{d: d, commands: commands}
}

type File func(path string) (*os.File, fs.FileInfo, error)

func (d *Domain) Probe(ctx context.Context, p proto.ConditionProbe, file File) (proto.ConditionSample, error) {
	if len(p.Pattern) > 512 || len(p.Pointer) > 512 || len(p.Equals) > 4096 {
		return proto.ConditionSample{}, errors.New("probe assertion is too large")
	}
	switch p.Kind {
	case "process":
		if p.PID <= 0 {
			return proto.ConditionSample{}, errors.New("PID must be positive")
		}
		alive, mark := d.d.Process(p.PID)
		if !alive {
			return proto.ConditionSample{State: "exited", Matched: true}, nil
		}
		return proto.ConditionSample{State: "running", Value: mark}, nil
	case "command":
		return d.command(ctx, p)
	case "file":
		return observeFile(p, file)
	default:
		return proto.ConditionSample{}, errors.New("unsupported node probe")
	}
}

// Configured reports whether name is backed by an absolute executable path in
// PERSONA_WATCH_COMMANDS, matching the exact admission check command() enforces.
func (d *Domain) Configured(name string) bool {
	if d == nil {
		return false
	}
	argv := d.commands[name]
	return len(argv) > 0 && filepath.IsAbs(argv[0])
}

func (d *Domain) command(ctx context.Context, p proto.ConditionProbe) (proto.ConditionSample, error) {
	if !d.Configured(p.Command) {
		return proto.ConditionSample{}, probeNotConfiguredError{}
	}
	argv := d.commands[p.Command]
	if len(p.Args) > maxArgs {
		return proto.ConditionSample{}, errors.New("too many probe arguments")
	}
	for _, a := range p.Args {
		if a == "" || len(a) > maxArgBytes || !utf8.ValidString(a) || strings.HasPrefix(a, "-") || strings.ContainsFunc(a, unicode.IsControl) {
			return proto.ConditionSample{}, errors.New("invalid probe argument")
		}
	}
	code, stdout, err := d.d.Run(ctx, append(slices.Clip(argv), p.Args...))
	if err != nil {
		return proto.ConditionSample{}, err
	}
	want := 0
	if p.Exit != nil {
		want = *p.Exit
	}
	sample := proto.ConditionSample{State: "exit:" + strconv.Itoa(code), Matched: code == want}
	if p.Pattern != "" {
		pattern, err := regexp.Compile(p.Pattern)
		if err != nil {
			return proto.ConditionSample{}, err
		}
		sample.Matched = sample.Matched && pattern.MatchString(stdout)
	}
	if p.Pointer != "" || p.Equals != nil {
		value, ok := conditioneval.JSON([]byte(stdout), p.Pointer, p.Equals)
		sample.Value, sample.Matched = value, sample.Matched && ok
	}
	return sample, nil
}

func observeFile(p proto.ConditionProbe, file File) (proto.ConditionSample, error) {
	f, st, err := file(p.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return proto.ConditionSample{State: "missing"}, nil
	}
	if err != nil {
		return proto.ConditionSample{}, err
	}
	defer f.Close()
	switch p.Action {
	case "exists":
		return proto.ConditionSample{State: "exists", Matched: true}, nil
	case "mtime":
		return proto.ConditionSample{State: "exists", Value: strconv.FormatInt(st.ModTime().UnixNano(), 10)}, nil
	case "log":
		pattern, err := regexp.Compile(p.Pattern)
		if err != nil {
			return proto.ConditionSample{}, err
		}
		if _, err := f.Seek(max(0, st.Size()-sampleLimit), io.SeekStart); err != nil {
			return proto.ConditionSample{}, err
		}
		body, err := io.ReadAll(io.LimitReader(f, sampleLimit))
		return proto.ConditionSample{State: "exists", Matched: pattern.Match(body)}, err
	default:
		return proto.ConditionSample{}, errors.New("unsupported file probe action")
	}
}

func run(ctx context.Context, argv []string) (int, string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.SysProcAttr = osproc.GroupAttr()
	cmd.Cancel = func() error { return osproc.StopGroup(cmd.Process.Pid, true) }
	cmd.WaitDelay = time.Second
	cmd.Env = []string{}
	var out osproc.TailBuffer
	cmd.Stdout = &out
	err := cmd.Run()
	if ctx.Err() != nil {
		return 0, "", ctx.Err()
	}
	var exited *exec.ExitError
	if errors.As(err, &exited) {
		return exited.ExitCode(), out.String(), nil
	}
	return 0, out.String(), err
}

func process(pid int) (bool, string) {
	if !osproc.AliveMine(pid) {
		return false, ""
	}
	identity, known := osproc.IdentifyKnown(pid)
	return !known || identity.Start != "", identity.Start
}
