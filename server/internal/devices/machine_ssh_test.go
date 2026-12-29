package devices

import (
	"context"
	"net"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/osproc"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

const sshPID = 42

// fakeSSHGroup tracks ssh and its ProxyCommand independently, even after ssh exits.
type fakeSSHGroup struct {
	parent, proxy, reaped bool
}

func (g *fakeSSHGroup) command() nodeCommand {
	return nodeCommand{Cmd: &exec.Cmd{Process: &os.Process{Pid: sshPID}}, processes: g.processes()}
}

// Abandoning a handshake must take the ProxyCommand down even when ssh already exited.
// Model the process group in memory. The handshake, cancellation, wait and sweep run through Machine.open.
func TestAbandonedSSHHandshakeKillsProxyCommand(t *testing.T) {
	for _, name := range []string{"parent_running", "parent_exited"} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) { checkSSHHandshake(t, name == "parent_exited") })
		})
	}
}

func checkSSHHandshake(t *testing.T, parentExits bool) {
	m := newMachine(newTestDevices(t), MachineConfig{ID: "box", Kind: "ssh"})
	manager, ssh := net.Pipe()
	defer manager.Close()
	defer ssh.Close()
	group := &fakeSSHGroup{parent: true, proxy: true}
	m.nodeCmd = func(ctx context.Context) nodeCommand {
		cmd := group.command()
		cmd.start = func() (nodeStdio, error) {
			if !reflect.DeepEqual(cmd.SysProcAttr, osproc.GroupAttr()) || cmd.WaitDelay != shutdownStepTimeout {
				t.Errorf("ssh group or drain bound missing: %+v, %v", cmd.SysProcAttr, cmd.WaitDelay)
			}
			// exec.Cmd only needs to signal a parent that has not already exited.
			stopped := make(chan struct{})
			if parentExits {
				close(stopped)
			} else {
				context.AfterFunc(ctx, func() {
					if err := cmd.Cancel(); err != nil {
						t.Error(err)
					}
					ssh.Close()
					close(stopped)
				})
			}
			wait := func() error {
				<-stopped
				if group.parent || !parentExits && group.proxy {
					t.Errorf("cancellation left processes running: %+v", group)
				}
				group.reaped = true
				// A proxy forked during cancellation also needs the post-Wait sweep.
				group.proxy = true
				return nil
			}
			return nodeStdio{stdin: manager, stdout: manager, stderr: strings.NewReader(""), wait: wait}, nil
		}
		return cmd
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- m.connect(ctx) }()
	if _, _, err := rpc.ReadFirstLine(ssh, 64<<10); err != nil {
		t.Fatal(err)
	}
	if parentExits {
		group.parent = false
		ssh.Close()
		synctest.Wait() // EOF must clean up the group before the next handshake, without cancellation.
		if !group.reaped || group.proxy {
			t.Fatalf("before retry: %+v", group)
		}
	}
	cancel()
	select {
	case err := <-done:
		if err == nil || !group.reaped || group.parent || group.proxy {
			t.Fatalf("handshake error=%v, process group=%+v", err, group)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("closing the handshake did not close ssh")
	}
}
