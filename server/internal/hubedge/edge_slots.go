//go:build unix

package hubedge

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/shannon0321/jarvis/server/internal/procs"
)

// binaryImage identifies an exact executable file generation across filesystem
// inode reuse and coarse mtime ticks by capturing device/inode, size, mtime,
// and SHA-256 content digest from a single open file descriptor.
type binaryImage struct {
	info   os.FileInfo
	digest [sha256.Size]byte
}

func readBinaryImage(path string) (*binaryImage, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return nil, err
	}
	var sum [sha256.Size]byte
	h.Sum(sum[:0])
	return &binaryImage{info: info, digest: sum}, nil
}

func sameFileMeta(a, b os.FileInfo) bool {
	return a != nil && b != nil &&
		os.SameFile(a, b) &&
		a.Size() == b.Size() &&
		a.ModTime().Equal(b.ModTime())
}

func (b *binaryImage) same(other *binaryImage) bool {
	return b != nil && other != nil &&
		sameFileMeta(b.info, other.info) &&
		b.digest == other.digest
}

// proc is one slot: a hub process the edge started.
type proc struct {
	name, binary string
	image        *binaryImage
	cmd          *exec.Cmd
	out          *lineWriter
	msgs         chan Msg // closed once the slot's pipe ends
	exited       chan struct{}
	exitCode     int
	hello        Msg
	sockets      map[string]string      // port -> path
	found        map[string]os.FileInfo // path -> the file already there when the slot started (not its own)
	started      time.Time
	released     atomic.Bool // the edge asked it to stop (release or drain)
	overlap      bool        // its standby said Overlap (Msg.Overlap)
}

func (p *proc) send(m Msg) { _ = p.out.send(m) }

func (p *proc) alive() bool {
	select {
	case <-p.exited:
		return false
	default:
		return true
	}
}

// slotNames are the names a slot can take: two take turns; a third and a fourth are for while drained slots still
// finish their requests under theirs.
const slotNames = "abcd"

// spawn starts binary as the next slot: standby waits for activate, otherwise it serves at once. It takes the first
// name neither the slot that served last nor a drained one still running uses, so a standby never shares another
// slot's sockets (nor removes them as it exits), however many standbys failed before it. Switches so close together
// that every other name is a drained slot's wait for one of those to end (its watcher kills it at the latest).
func (e *edge) spawn(binary string, standby bool) (*proc, error) {
	name := e.freeName()
	for name == "" {
		select {
		case <-e.ctx.Done():
			return nil, e.ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
		name = e.freeName()
	}
	p := &proc{name: name, binary: binary, msgs: make(chan Msg, 8), exited: make(chan struct{}),
		sockets: map[string]string{}, found: map[string]os.FileInfo{}}
	var socks string
	for _, ln := range e.o.Listeners {
		_, port, _ := net.SplitHostPort(ln.Addr().String())
		path := filepath.Join(e.o.RunDir, "slot-"+name+"-"+port+".sock")
		p.sockets[port] = path
		if fi, err := os.Lstat(path); err == nil {
			p.found[path] = fi
		}
		if socks != "" {
			socks += ";"
		}
		socks += port + "=" + path
	}
	image, err := readBinaryImage(binary)
	if err != nil {
		return nil, err
	}
	p.image = image
	toSlotR, toSlotW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	fromSlotR, fromSlotW, err := os.Pipe()
	if err != nil {
		_ = toSlotR.Close()
		_ = toSlotW.Close()
		return nil, err
	}
	role := "active"
	if standby {
		role = "standby"
	}
	env := procs.ChildEnv(append(os.Environ(), EnvSlot+"="+name, EnvRole+"="+role, EnvSockets+"="+socks))
	cmd := exec.Command(binary, e.o.Args...)
	cmd.Env = env
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	cmd.ExtraFiles = []*os.File{toSlotR, fromSlotW}       // fds 3 and 4 (slot.go)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} // its own group: what it started goes with it (kill)
	err = cmd.Start()
	_ = toSlotR.Close()
	_ = fromSlotW.Close()
	if err != nil {
		_ = toSlotW.Close()
		_ = fromSlotR.Close()
		return nil, err
	}
	p.cmd, p.out, p.started = cmd, &lineWriter{w: toSlotW}, time.Now()
	go readMsgs(fromSlotR, p.msgs)
	go func() {
		_ = cmd.Wait()
		p.exitCode = cmd.ProcessState.ExitCode()
		_ = toSlotW.Close()
		_ = fromSlotR.Close()
		p.removeSockets()
		close(p.exited)
	}()
	e.logf("hub edge: slot %s started (%s, %s, pid %d)", name, binary, role, cmd.Process.Pid)
	return p, nil
}

func (e *edge) freeName() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, c := range slotNames {
		if n := string(c); n != e.served && e.drainers[n] == nil {
			return n
		}
	}
	return ""
}

// removeSockets removes the socket files p left behind, and only those: a file that was already there when p started
// and is still the same one (same inode and modification time: a file system may hand a freed inode out again) is not
// p's, since p never listened, so it stays.
func (p *proc) removeSockets() {
	for _, path := range p.sockets {
		now, err := os.Lstat(path)
		if err != nil {
			continue
		}
		if was, ok := p.found[path]; ok && os.SameFile(was, now) && was.ModTime().Equal(now.ModTime()) {
			continue
		}
		_ = os.Remove(path)
	}
}

// await reads p's messages until want: hello is kept on the way. A failed message, the slot exiting or the time
// running out is the error.
func (e *edge) await(p *proc, want string, within time.Duration) error {
	t := time.NewTimer(within)
	defer t.Stop()
	for {
		select {
		case m, ok := <-p.msgs:
			if !ok {
				<-p.exited
				return fmt.Errorf("it exited (code %d)", p.exitCode)
			}
			switch m.T {
			case MsgHello:
				p.hello = m
			case MsgStandby:
				p.overlap = m.Overlap
			case MsgReady:
				if want == MsgReady && m.Admission {
					// The Manager uses the same TCP edge as the apps. The slot
					// gates app requests while its control channel connects.
					e.setActive(p)
					want = MsgAdmitted
					continue
				}
			case MsgAdmitted:
				if want == MsgAdmitted && (m.PID != p.hello.PID || m.ManagerSince == 0 || m.Version == "") {
					return errors.New("invalid Manager admission receipt")
				}
			case MsgFailed:
				return errors.New(m.Reason)
			}
			if m.T == want {
				return nil
			}
		case <-t.C:
			return fmt.Errorf("no %s within %s", want, within)
		case <-e.ctx.Done():
			return e.ctx.Err()
		}
	}
}

// kill ends p and what it started, at once.
func (e *edge) kill(p *proc) {
	if p == nil || !p.alive() {
		return
	}
	_ = syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL)
	<-p.exited
}

// release asks p to stop the way a planned stop does and waits for it; past ReleaseWait it is killed.
func (e *edge) release(p *proc) {
	if p == nil || !p.alive() {
		return
	}
	p.released.Store(true)
	p.send(Msg{T: MsgRelease})
	select {
	case <-p.exited:
	case <-time.After(e.o.ReleaseWait):
		e.logf("hub edge: slot %s did not stop within %s: killed", p.name, e.o.ReleaseWait)
		e.kill(p)
	}
}

// drain asks p to hand over and waits until it says drained (or exits); past ReleaseWait it is killed, as release does.
// A drained slot goes on finishing the requests it has while the next one serves: it is watched apart, and killed if it
// is still running DrainWait (plus the stop's own ReleaseWait) later.
func (e *edge) drain(p *proc) {
	if p == nil || !p.alive() {
		return
	}
	p.released.Store(true)
	p.send(Msg{T: MsgDrain})
	if err := e.await(p, MsgDrained, e.o.ReleaseWait); err != nil {
		if p.alive() {
			e.logf("hub edge: slot %s did not hand over within %s (%v): killed", p.name, e.o.ReleaseWait, err)
			e.kill(p)
		}
		return
	}
	e.logf("hub edge: slot %s handed over; it finishes its requests (up to %s)", p.name, e.o.DrainWait)
	e.mu.Lock()
	e.drainers[p.name] = p
	e.mu.Unlock()
	go func() {
		limit := time.NewTimer(e.o.DrainWait + e.o.ReleaseWait)
		defer limit.Stop()
		msgs := p.msgs
		for done := false; !done; {
			select {
			case _, ok := <-msgs: // nothing more is expected: read on, so its pipe never fills
				if !ok {
					msgs = nil
				}
			case <-p.exited:
				e.logf("hub edge: drained slot %s finished its requests and stopped", p.name)
				done = true
			case <-limit.C:
				e.logf("hub edge: drained slot %s still runs after %s: killed", p.name, e.o.DrainWait+e.o.ReleaseWait)
				e.kill(p)
				done = true
			}
		}
		e.mu.Lock()
		delete(e.drainers, p.name)
		e.mu.Unlock()
	}()
}

// endDrains is the edge stopping: drained slots get ReleaseWait more to finish, then are killed.
func (e *edge) endDrains() {
	e.mu.Lock()
	var left []*proc
	for _, p := range e.drainers {
		left = append(left, p)
	}
	e.mu.Unlock()
	deadline := time.NewTimer(e.o.ReleaseWait)
	defer deadline.Stop()
	expired := false
	for _, p := range left {
		if !expired {
			select {
			case <-p.exited:
				continue
			case <-deadline.C:
				expired = true
			}
		}
		e.kill(p)
	}
}

// startActive runs binary as a slot that serves at once and waits until it does.
func (e *edge) startActive(binary string) (*proc, error) {
	p, err := e.spawn(binary, false)
	if err != nil {
		return nil, err
	}
	if err := e.await(p, MsgReady, e.o.ActivateWait); err != nil {
		e.kill(p)
		return nil, err
	}
	e.logf("hub edge: slot %s serving (%s, build %d)", p.name, p.hello.Version, p.hello.Build)
	return p, nil
}
