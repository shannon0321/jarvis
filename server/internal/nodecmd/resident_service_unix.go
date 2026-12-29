//go:build linux || darwin

package nodecmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"

	"github.com/shannon0321/jarvis/server/internal/backoff"
	"github.com/shannon0321/jarvis/server/internal/link"
	"github.com/shannon0321/jarvis/server/internal/node"
	"github.com/shannon0321/jarvis/server/internal/node/doctor"
	"github.com/shannon0321/jarvis/server/internal/node/runnergen"
	"github.com/shannon0321/jarvis/server/internal/noderunner"
	"github.com/shannon0321/jarvis/server/internal/osproc"
	"github.com/shannon0321/jarvis/server/internal/residentlock"
)

const residentServiceSupported = true

const (
	nodeAttachLogMax   = 10 << 20
	nodeAttachLogEvery = time.Minute
)

// legacyService says that launchd or systemd started this very process, `node --attach`, from a definition older than
// `node --service`: the node and all its agents in one process, which no update can replace while one of them works. It
// runs as the service instead, and the definition stays as it is. What a shell or an Agent starts has the service
// manager's environment too, but is not its child, and stays the one process it was asked for.
func legacyService(goos string, getenv func(string) string, pid, ppid int) bool {
	if goos == "darwin" {
		return ppid == 1 && doctor.IsNodeLaunchdLabel(getenv("XPC_SERVICE_NAME"))
	}
	return getenv("SYSTEMD_EXEC_PID") == strconv.Itoa(pid)
}

// The service process supervises the holder of node-attach.sock. It never owns
// the runtime RPC peer, CLI pipes, MCP endpoint or session state. A replacement
// therefore adopts the listener owner without moving any in-flight RPCs.
func runResidentService(ctx context.Context, build Build, hup <-chan os.Signal) error {
	noderunner.DefaultOn() // the service, its host and its runners run every driver in a runner unless told "off"
	socket := node.AttachSocketPath()
	if err := os.MkdirAll(filepath.Dir(socket), 0o700); err != nil {
		return err
	}
	lock, err := link.LockFileHandle(socket+".service", false)
	if err != nil {
		return fmt.Errorf("resident service lock: %w", err)
	}
	defer lock.Close()
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	serving, err := os.Stat(exe)
	if err != nil {
		return err
	}
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	var child <-chan struct{}
	dir := filepath.Dir(socket)
	runners := noderunner.Dir(dir)
	logPath := filepath.Join(dir, "node-attach.log")
	var nextLogCheck time.Time
	signing := residentSigning(build.Program)
	var checked os.FileInfo
	var ready bool
	for {
		if ctx.Err() != nil {
			return nil
		}
		if now := time.Now(); !now.Before(nextLogCheck) {
			nextLogCheck = now.Add(nodeAttachLogEvery)
			if err := rotateNodeAttachLog(logPath, nodeAttachLogMax); err != nil {
				log.Printf("node attach log rotation: %v", err)
			}
		}
		current, err := os.Stat(exe)
		if err == nil && (checked == nil || !os.SameFile(current, checked)) {
			ready = signing.Ready(ctx, exe)
			if !ready {
				log.Print("node signing: runners paused until a signed replacement or a reload after signing setup")
			}
			if ready && !os.SameFile(current, serving) {
				// A verified successor selects the kinds its own executable can start.
				info, err := residentReplacementInfo(ctx, exe, build.Program)
				if err == nil && info.ResidentService {
					if verified, err := os.Stat(exe); err == nil && os.SameFile(current, verified) {
						lock.Close()
						return osproc.Exec(exe, []string{os.Args[0], "node", "--service"}, os.Environ())
					}
				}
			}
			checked = current
		}
		if ready {
			ensureRunners(exe, runners, checked)
		}
		if child == nil {
			owned, err := residentlock.Held(socket)
			if err != nil {
				return err
			}
			retiring, err := residentlock.RetirementRequested(socket)
			if err != nil {
				return err
			}
			if !owned && !retiring {
				child, err = startResidentHost(exe, socket)
				if err != nil {
					return err
				}
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-hup:
			// A repaired keychain can now admit the same file.
			checked = nil
		case <-child:
			child = nil
			// A failed host start is retried at the fixed supervisor cadence.
			select {
			case <-ctx.Done():
				return nil
			case <-ticker.C:
			}
		case <-ticker.C:
		}
	}
}

// The service manager and detached children keep append descriptors across reloads.
// Preserve their inode and retain only the newest segment of the old log.
func rotateNodeAttachLog(path string, limit int64) error {
	active, err := os.OpenFile(path, os.O_RDWR, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer active.Close()
	info, err := active.Stat()
	if err != nil || info.Size() <= limit {
		return err
	}
	archive, err := os.CreateTemp(filepath.Dir(path), ".node-attach-*")
	if err != nil {
		return err
	}
	defer os.Remove(archive.Name())
	_, copyErr := io.CopyN(archive, io.NewSectionReader(active, info.Size()-limit, limit), limit)
	if err := errors.Join(copyErr, archive.Close()); err != nil {
		return err
	}
	if err := os.Rename(archive.Name(), path+".1"); err != nil {
		return err
	}
	return active.Truncate(0)
}

// ensureRunners starts, for each kind PERSONA_NODE_RUNNERS names, a runner (noderunner) of the build installed at exe
// when none alive runs it: an older generation still alive drains to it (runnergen). Two generations of a kind hold the
// start back (the current and one draining). A generation past runnergen.DrainBound stops holding it back
// (runnergen.Admit). A runner that never registers, or ends soon after it did, is started
// again at a growing pace (runnerStart) while the older generation keeps serving; another build starts at once. The
// runner names its own generation. Leave an unchecked replacement for the next service pass.
func ensureRunners(exe, dir string, checked os.FileInfo) {
	if current, err := os.Stat(exe); err != nil || !os.SameFile(current, checked) {
		return
	}
	fp := noderunner.Fingerprint(exe)
	if fp == "" {
		return
	}
	entries, _ := noderunner.List(dir)
	lineup := runnergen.Lineup(entries, fp, time.Now())
	for _, kind := range noderunner.Enabled() {
		running, admitted := runnergen.Admit(lineup, kind, fp)
		start := runnerStarts[kind]
		if start == nil || start.build != fp {
			start = newRunnerStart(fp)
			runnerStarts[kind] = start
		}
		if !start.due(time.Now(), running) || !admitted {
			continue
		}
		output, err := os.OpenFile(filepath.Join(filepath.Dir(filepath.Dir(dir)), "node-attach.log"), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
		if err != nil {
			continue
		}
		cmd := exec.Command(exe, "node", "runner", "--kind", kind)
		cmd.SysProcAttr = osproc.DetachedAttr() // its own session: neither the host's exec nor the service's stop reaches it
		cmd.Stdout, cmd.Stderr = output, output
		if again := start.started(time.Now()); start.tries > 1 {
			log.Printf("runner %s: start %d of the installed build, the next in %s unless it stays up", kind, start.tries, again)
		}
		if err := cmd.Start(); err != nil {
			log.Printf("runner %s: %v", kind, err)
		} else {
			go func() { _ = cmd.Wait() }()
		}
		_ = output.Close()
	}
}

// runnerStarts is how the service last started each kind's runner (ensureRunners runs on one goroutine).
var runnerStarts = map[string]*runnerStart{}

// runnerStart paces the starts of one kind's runner of one build.
type runnerStart struct {
	build    string
	pace     backoff.Backoff
	at, next time.Time     // the last start, and the earliest next one
	up       time.Duration // how long after at it was last seen running; 0 when it never registered
	tries    int
}

func newRunnerStart(build string) *runnerStart {
	return &runnerStart{build: build, pace: backoff.Backoff{First: 10 * time.Second, Max: 10 * time.Minute, Steady: time.Minute}}
}

// due says whether the runner may be started now, given whether it runs.
func (s *runnerStart) due(now time.Time, running bool) bool {
	if running {
		s.up = now.Sub(s.at) // one this service did not start (at is zero) has been up for long
		return false
	}
	return !now.Before(s.next)
}

// started notes a start and returns the wait before the next.
func (s *runnerStart) started(now time.Time) time.Duration {
	if s.up >= s.pace.Steady {
		s.tries = 0
	}
	wait := s.pace.After(s.up)
	s.at, s.next, s.up = now, now.Add(wait), 0
	s.tries++
	return wait
}

func startResidentHost(exe, socket string) (<-chan struct{}, error) {
	output, err := os.OpenFile(filepath.Join(filepath.Dir(socket), "node-attach.log"), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	defer output.Close()
	cmd := exec.Command(exe, "node", "--attach", "--supervised")
	cmd.SysProcAttr = osproc.DetachedAttr()
	cmd.Stdout, cmd.Stderr = output, output
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	done := make(chan struct{})
	go func() {
		if err := cmd.Wait(); err != nil {
			log.Printf("resident host exited: %v", err)
		}
		close(done)
	}()
	return done, nil
}
