// Package interactivetty runs a session's interactive command in a dedicated terminal.
package interactivetty

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/shannon0321/jarvis/server/internal/host"
	"github.com/shannon0321/jarvis/server/internal/nodeclient"
	"github.com/shannon0321/jarvis/server/internal/osproc"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/screen"
	"github.com/shannon0321/jarvis/server/internal/shellcmd"
	"github.com/shannon0321/jarvis/server/internal/ttyexec"
)

const (
	RunnerCommand    = "tty-runner"
	SpaceKind        = "interactive_tty"
	SpaceLabelPrefix = "Interactive · "
	requestLimit     = 64 << 10
	outputLimit      = 64 << 10
	startTimeout     = 15 * time.Second
	closeTimeout     = 5 * time.Second
	promptPoll       = 250 * time.Millisecond
)

type Request = ttyexec.Request
type Result = ttyexec.Result

type ActiveTerminal struct {
	ID         string
	SessionID  string
	SpaceID    string
	PaneID     string
	Command    string
	Title      string
	PromptHint string
	Prompt     string // observed in the pane; a caller's hint is display metadata
	StartedAt  time.Time
}

func (a *ActiveTerminal) Status() string {
	if a.Prompt != "" {
		return proto.StatusBlocked
	}
	return proto.StatusWorking
}

func (a *ActiveTerminal) Facet() *proto.InteractiveTerminal {
	return &proto.InteractiveTerminal{ID: a.ID, PaneID: a.PaneID, Command: a.Command, Title: a.Title,
		PromptHint: cmp.Or(a.Prompt, a.PromptHint), StartedAt: a.StartedAt}
}

// TerminalHost is the part of the node's herdr host used by the domain.
type TerminalHost interface {
	CreateSpace(context.Context, string, string) (*host.Created, error)
	Run(context.Context, host.PaneRef, string) error
	Watch(context.Context, []host.PaneRef, func(bool)) error
	Read(context.Context, host.PaneRef, host.ReadOpts) (string, error)
	Close(context.Context, host.PaneRef, string, string) error
}

type Clock interface {
	Now() time.Time
	After(time.Duration) <-chan time.Time
}

type systemClock struct{}

func (systemClock) Now() time.Time                         { return time.Now() }
func (systemClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

type Dependencies struct {
	TerminalHost   TerminalHost
	Clock          Clock
	Executable     string
	Logf           func(string, ...any)
	OnStateChanged func(sessionID string, active *ActiveTerminal)
}

type Domain struct {
	deps   Dependencies
	mu     sync.Mutex
	busy   map[string]*terminalRun
	spaces map[string]int
}

type terminalRun struct {
	id     string
	cancel context.CancelCauseFunc
	done   chan struct{}
}

var ErrTerminated = errors.New("interactive terminal was terminated")
var ErrTerminalClosed = errors.New("interactive terminal is closed")

func New(deps Dependencies) *Domain {
	if deps.Clock == nil {
		deps.Clock = systemClock{}
	}
	return &Domain{deps: deps, busy: make(map[string]*terminalRun), spaces: make(map[string]int)}
}

// OwnsSpace reports whether spaceID is a temporary workspace currently managed by this domain.
func (d *Domain) OwnsSpace(spaceID string) bool {
	if d == nil || spaceID == "" {
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.spaces[spaceID] > 0
}

// MapOwnsSpace reports whether any active terminal in m belongs to spaceID.
func MapOwnsSpace(m *sync.Map, spaceID string) bool {
	if m == nil || spaceID == "" {
		return false
	}
	owned := false
	prefix := spaceID + ":"
	m.Range(func(_, value any) bool {
		active, _ := value.(*ActiveTerminal)
		if active != nil && (active.SpaceID == spaceID || strings.HasPrefix(active.PaneID, prefix)) {
			owned = true
			return false
		}
		return true
	})
	return owned
}

// IsTemporarySpace reports whether space is a temporary interactive command workspace
// and must not claim folder-level workspace grouping.
func IsTemporarySpace(space host.Space, owned func(string) bool) bool {
	if owned != nil && space.ID != "" && owned(space.ID) {
		return true
	}
	if space.WorkspaceKind == SpaceKind {
		return true
	}
	return hasTemporaryLabel(space.Label) || hasTemporaryLabel(space.DisplayName)
}

func hasTemporaryLabel(label string) bool {
	if strings.HasPrefix(label, SpaceLabelPrefix) {
		return true
	}
	if _, rest, ok := strings.Cut(label, " · "); ok {
		return strings.HasPrefix(rest, SpaceLabelPrefix)
	}
	return false
}

func (d *Domain) trackSpace(spaceID string) {
	if spaceID == "" {
		return
	}
	d.mu.Lock()
	if d.spaces == nil {
		d.spaces = make(map[string]int)
	}
	d.spaces[spaceID]++
	d.mu.Unlock()
}

func (d *Domain) untrackSpace(spaceID string) {
	if spaceID == "" {
		return
	}
	d.mu.Lock()
	if n := d.spaces[spaceID]; n <= 1 {
		delete(d.spaces, spaceID)
	} else {
		d.spaces[spaceID] = n - 1
	}
	d.mu.Unlock()
}

// Terminate cancels the temporary terminal lease and waits for its runner and pane cleanup.
func (d *Domain) Terminate(ctx context.Context, session, id string) error {
	d.mu.Lock()
	run := d.busy[session]
	d.mu.Unlock()
	if run == nil || id == "" || run.id != id {
		return ErrTerminalClosed
	}
	run.cancel(ErrTerminated)
	select {
	case <-run.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Authorize verifies the socket peer against the node's managed session and returns its lifetime.
// The node checks that this session is allowed to run commands on the host.
type Authorize func(context.Context, net.Conn, nodeclient.Request) (sessionID string, lifetime context.Context)

// Handle serves tty.exec after the node has bound ctx to the lifetime of the socket connection.
func (d *Domain) Handle(ctx context.Context, peer net.Conn, wire nodeclient.Request, authorize Authorize) ttyexec.Reply {
	if len(wire.Input) > requestLimit {
		return ttyexec.Reply{Error: "interactive command request is too large"}
	}
	var req Request
	if json.Unmarshal(wire.Input, &req) != nil {
		return ttyexec.Reply{Error: "invalid interactive command request"}
	}
	sessionID, lifetime := authorize(ctx, peer, wire)
	if sessionID == "" || lifetime == nil {
		return ttyexec.Reply{Error: "interactive commands require an authorized local session"}
	}
	req.SessionID = sessionID
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(lifetime, cancel)()
	if err := lifetime.Err(); err != nil {
		return ttyexec.Reply{Error: err.Error()}
	}
	result, err := d.Run(ctx, req)
	if err != nil {
		return ttyexec.Reply{Error: err.Error()}
	}
	return ttyexec.Reply{Result: &result}
}

// Run waits for one interactive command. All published snapshots are immutable copies.
func (d *Domain) Run(ctx context.Context, req Request) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if err := validate(req); err != nil {
		return Result{}, err
	}
	if !runnerSupported || d.deps.TerminalHost == nil || !filepath.IsAbs(d.deps.Executable) || !display(d.deps.Executable, 4096) {
		return Result{}, errors.New("interactive terminals are unavailable")
	}
	ctx, cancelRun := context.WithCancelCause(ctx)
	defer cancelRun(nil)
	run := &terminalRun{id: nodeclient.NewAttempt(), cancel: cancelRun, done: make(chan struct{})}
	d.mu.Lock()
	_, busy := d.busy[req.SessionID]
	if !busy {
		d.busy[req.SessionID] = run
	}
	d.mu.Unlock()
	if busy {
		return Result{}, errors.New("this session already has an interactive terminal")
	}
	defer func() {
		d.mu.Lock()
		delete(d.busy, req.SessionID)
		close(run.done)
		d.mu.Unlock()
	}()

	dir, err := os.MkdirTemp("", "persona-tty-")
	if err != nil {
		return Result{}, errors.New("could not create interactive command state")
	}
	defer os.RemoveAll(dir)
	socket := filepath.Join(dir, "s")
	listener, err := osproc.Listen("unix", socket)
	if err != nil {
		return Result{}, errors.New("could not open interactive command control socket")
	}
	ln := listener.(*osproc.UnixListener)
	defer ln.Close()

	title := req.Title
	if title == "" {
		title = filepath.Base(req.Command)
	}
	th := d.deps.TerminalHost
	// Finish the create RPC inside its own bound so cancellation can still close a pane created by herdr.
	open, cancelOpen := context.WithTimeout(context.WithoutCancel(ctx), startTimeout)
	pane, err := th.CreateSpace(open, req.Cwd, SpaceLabelPrefix+title)
	cancelOpen()
	publish := d.deps.OnStateChanged
	published := false
	if pane != nil && pane.Pane.ID != "" {
		d.trackSpace(pane.SpaceID)
		defer func() {
			defer d.untrackSpace(pane.SpaceID)
			if published {
				publish(req.SessionID, nil)
			}
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), closeTimeout)
			defer cancel()
			if err := th.Close(cleanup, pane.Pane, pane.SpaceID, pane.SlotID); err != nil && d.deps.Logf != nil {
				d.deps.Logf("interactive terminal: pane cleanup failed")
			}
		}()
	}
	if ctx.Err() != nil {
		return Result{}, ctx.Err()
	}
	if err != nil || pane == nil || pane.Pane.ID == "" {
		return Result{}, errors.New("could not open an interactive terminal")
	}

	launch, cancelLaunch := context.WithTimeout(ctx, startTimeout)
	// Start a fresh child of the pane's shell, passing only the control socket path on its command line.
	err = th.Run(launch, pane.Pane, shellcmd.Quote(d.deps.Executable)+" "+RunnerCommand+" "+shellcmd.Quote(socket))
	cancelLaunch()
	if ctx.Err() != nil {
		return Result{}, ctx.Err()
	}
	if err != nil {
		return Result{}, errors.New("could not start the interactive terminal runner")
	}

	active := ActiveTerminal{
		ID: run.id, SessionID: req.SessionID, SpaceID: pane.SpaceID, PaneID: pane.Pane.String(),
		Command: req.Command, Title: title, PromptHint: req.PromptHint, StartedAt: d.deps.Clock.Now(),
	}
	if publish != nil {
		published = true
		snapshot := active
		publish(req.SessionID, &snapshot)
	}
	result, err := d.wait(ctx, ln, dir, req, pane, active)
	if errors.Is(context.Cause(ctx), ErrTerminated) {
		return Result{}, ErrTerminated
	}
	return result, err
}

func (d *Domain) wait(ctx context.Context, ln *osproc.UnixListener, dir string, req Request, pane *host.Created, active ActiveTerminal) (Result, error) {
	done := make(chan ttyexec.Reply, 1)
	go func() {
		done <- exchange(ctx, ln, dir, req)
	}()
	watchCtx, stopWatch := context.WithCancel(ctx)
	defer stopWatch()
	changed := make(chan struct{}, 1)
	var pulse <-chan time.Time
	if d.deps.OnStateChanged != nil {
		pulse = d.deps.Clock.After(promptPoll)
		go func() {
			_ = d.deps.TerminalHost.Watch(watchCtx, []host.PaneRef{pane.Pane}, func(bool) {
				select {
				case changed <- struct{}{}:
				default:
				}
			})
		}()
	}
	for {
		select {
		case reply := <-done:
			if ctx.Err() != nil {
				return Result{}, ctx.Err()
			}
			if reply.Error != "" {
				return Result{}, errors.New(reply.Error)
			}
			result := *reply.Result
			result.Duration = d.deps.Clock.Now().Sub(active.StartedAt)
			return result, nil
		case <-ctx.Done():
			// The runner observes the closed lease and kills the foreground group before replying.
			<-done
			return Result{}, ctx.Err()
		case <-pulse:
			pulse = d.deps.Clock.After(promptPoll)
			d.readPrompt(watchCtx, pane.Pane, &active)
		case <-changed:
			d.readPrompt(watchCtx, pane.Pane, &active)
		}
	}
}

func (d *Domain) readPrompt(ctx context.Context, pane host.PaneRef, active *ActiveTerminal) {
	visible, err := d.deps.TerminalHost.Read(ctx, pane, host.ReadOpts{Source: "visible", Lines: 12})
	if err != nil {
		return
	}
	if prompt := screen.CommandPrompt(visible); prompt != active.Prompt {
		active.Prompt = prompt
		snapshot := *active
		d.deps.OnStateChanged(snapshot.SessionID, &snapshot)
	}
}

func validate(req Request) error {
	switch {
	case req.SessionID == "" || !display(req.SessionID, 256) || strings.ContainsAny(req.SessionID, " /\\"):
		return errors.New("invalid interactive command session")
	case !filepath.IsAbs(req.Cwd) || strings.ContainsRune(req.Cwd, 0):
		return errors.New("invalid interactive command working directory")
	case strings.TrimSpace(req.Command) == "" || !display(req.Command, 4096):
		return errors.New("invalid interactive command executable")
	case !display(req.Title, 160) || !display(req.PromptHint, 256):
		return errors.New("invalid interactive terminal title or hint")
	}
	size := len(req.Cwd) + len(req.Command) + len(req.Title) + len(req.PromptHint)
	for _, arg := range req.Args {
		if strings.ContainsRune(arg, 0) {
			return errors.New("invalid interactive command argument")
		}
		size += len(arg) + 1
	}
	for _, item := range req.Env {
		key, _, ok := strings.Cut(item, "=")
		if !ok || key == "" || strings.ContainsRune(item, 0) {
			return errors.New("invalid interactive command environment")
		}
		size += len(item) + 1
	}
	if size > requestLimit {
		return errors.New("interactive command request is too large")
	}
	return nil
}

func display(s string, limit int) bool {
	return len(s) <= limit && strings.IndexFunc(s, unicode.IsControl) < 0
}
