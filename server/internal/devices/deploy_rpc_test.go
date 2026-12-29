package devices

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

type updatingNode struct {
	mu                  sync.Mutex
	machine             *Machine
	peer                *rpc.Peer
	data                []byte
	expected            []byte
	begin               int
	commits             int
	confirms            int
	aborts              int
	resume              int64
	badOffset           bool
	busyCommit          bool
	busySession         bool
	sessionErr          error
	background          bool
	sessions            []proto.Session // when set, what sessions.list answers
	updateBusy          *bool           // with sessions: the node's update_busy (nil leaves it out)
	installErr          error
	stayOld             bool
	target              string // the build it confirms ("" the fixture hub's, new-build)
	committed           chan struct{}
	handoffGraceSeconds int
	stageWhileBusy      bool // the last commit asked to stage while the host works
	// seen, when set, hears every method; answer, when set, answers the settings and launcher questions of the
	// automatic update (an error: that one fails).
	seen   func(method string)
	answer func(method string) error
}

func (n *updatingNode) handle(_ context.Context, method string, params json.RawMessage) (any, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.seen != nil {
		n.seen(method)
	}
	switch method {
	case "claude.settings", "codex.settings", "agy.settings", "launchers.list", "worktree.status":
		if n.answer != nil {
			return map[string]any{}, n.answer(method)
		}
	case "sessions.list":
		if n.sessionErr != nil {
			return nil, n.sessionErr
		}
		if n.sessions != nil {
			if n.updateBusy != nil {
				return map[string]any{"sessions": n.sessions, "update_busy": *n.updateBusy}, nil
			}
			return map[string]any{"sessions": n.sessions}, nil
		}
		if n.background {
			return map[string]any{"sessions": []proto.Session{{SessionID: "background", Status: proto.StatusIdle, Background: []proto.BackgroundTask{{ID: "task", Kind: "shell"}}}}}, nil
		}
		if n.busySession {
			return map[string]any{"sessions": []proto.Session{{SessionID: "busy", Status: proto.StatusWorking}}}, nil
		}
		return map[string]any{"sessions": []proto.Session{}}, nil
	case "node.update.begin":
		var p struct {
			Size    int64  `json:"size"`
			SHA256  string `json:"sha256"`
			Version string `json:"version"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		sum := sha256.Sum256(n.expected)
		if p.Size != int64(len(n.expected)) || p.SHA256 != hex.EncodeToString(sum[:]) || p.Version != "new-build" {
			return nil, errors.New("wrong update metadata")
		}
		n.begin++
		n.data = append([]byte{}, n.expected[:n.resume]...)
		return map[string]any{"id": "update-one", "offset": n.resume}, nil
	case "node.update.chunk":
		var p struct {
			ID     string `json:"id"`
			Offset int64  `json:"offset"`
			Data   []byte `json:"data"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		if p.ID != "update-one" || p.Offset != int64(len(n.data)) || len(p.Data) > proto.UploadChunkBytes {
			return nil, errors.New("wrong chunk position or size")
		}
		n.data = append(n.data, p.Data...)
		offset := len(n.data)
		if n.badOffset {
			offset++
		}
		return map[string]any{"offset": offset}, nil
	case "node.update.commit":
		var p proto.NodeUpdateCommitParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		if p.HandoffGraceSeconds != nil {
			n.handoffGraceSeconds = *p.HandoffGraceSeconds
		}
		n.stageWhileBusy = p.StageWhileBusy
		n.commits++
		if n.busyCommit && n.commits == 1 {
			return nil, &rpc.Error{Code: "node_update_busy", Message: "node is busy"}
		}
		if n.installErr != nil {
			return nil, n.installErr
		}
		if !bytes.Equal(n.data, n.expected) {
			return nil, errors.New("commit before all bytes arrived")
		}
		if !n.stayOld {
			n.machine.mu.Lock()
			n.machine.info.Version = "new-build"
			n.machine.mu.Unlock()
		}
		if n.committed != nil {
			close(n.committed)
		}
		return map[string]any{"accepted": true}, nil
	case "node.update.confirm":
		var p struct{ Version string }
		_ = json.Unmarshal(params, &p)
		if want := n.target; p.Version != want && (want != "" || p.Version != "new-build") {
			return nil, errors.New("wrong confirmation version")
		}
		n.confirms++
		return map[string]any{"ok": true}, nil
	case "node.update.abort":
		n.aborts++
		return map[string]any{"ok": true}, nil
	}
	return nil, errors.New("unexpected method " + method)
}

func linkedDeployFixture(t *testing.T, kind string) (*Devices, *Machine, *updatingNode, string) {
	t.Helper()
	h := newTestDevices(t)
	h.cfg.HubVersion = "new-build"
	h.cfg.AutoUpdateNodes = true
	m := newMachine(h, MachineConfig{ID: "example-node", Name: "Example node", Kind: kind})
	m.deployRetry = 10 * time.Millisecond // a busy node is asked again at once, not after production's 2s
	m.online = true
	m.info = proto.NodeInfo{OS: "linux", Arch: "amd64", Version: "old-build", NodeUpdate: true}
	h.addEntry(m)
	n := &updatingNode{machine: m, expected: bytes.Repeat([]byte("a-binary-block"), proto.UploadChunkBytes/4)}
	toNode, nodeIn := io.Pipe()
	toHub, hubIn := io.Pipe()
	m.peer = rpc.New("hub", nodeIn)
	nodePeer := rpc.New("node", hubIn)
	n.peer = nodePeer
	m.peer.OnEvent = m.onEvent
	nodePeer.OnRequest = n.handle
	ctx, cancel := context.WithCancel(context.Background())
	h.mu.Lock()
	h.ctx = ctx
	h.mu.Unlock()
	t.Cleanup(func() { cancel(); toNode.Close(); toHub.Close() })
	go m.peer.Serve(ctx, toHub)
	go nodePeer.Serve(ctx, toNode)
	bin := filepath.Join(t.TempDir(), "personad-linux-amd64")
	if err := os.WriteFile(bin, n.expected, 0o755); err != nil {
		t.Fatal(err)
	}
	return h, m, n, bin
}

// A failed update stops showing once the node runs the hub's build, online; another build or offline, it stays (#2868).
func TestStaleDeployErrorClearsWhenTheNodeMatches(t *testing.T) {
	_, m, _, _ := linkedDeployFixture(t, kindLink)
	hub := m.d.hubVersion()
	if hub == "" {
		t.Fatal("the fixture's hub has no version")
	}
	m.deployErr = "检查电脑是否空闲失败：machine is offline"
	m.online, m.info.Version = true, "old-build"
	if s := m.snapshot(); s.DeployError == "" {
		t.Fatalf("another build: the failure is still news: %+v", s)
	}
	m.online, m.info.Version = false, hub
	if s := m.snapshot(); s.DeployError == "" {
		t.Fatalf("offline: the failure stays: %+v", s)
	}
	m.online = true
	if s := m.snapshot(); s.DeployError != "" {
		t.Fatalf("online with the hub's build: no stale failure: %+v", s)
	}
}

func TestSSHConnectedResidentUsesSafeUpdater(t *testing.T) {
	m := &Machine{cfg: MachineConfig{Kind: "ssh"}, via: "ssh", online: true}
	if m.rpcDeploymentLocked() {
		t.Fatal("legacy SSH node was sent to an updater it does not have")
	}
	m.info = proto.NodeInfo{
		Protocol: nodeproto.Version, Capabilities: []string{nodeproto.NodeUpdate}, NodeUpdate: true,
	}
	if !m.rpcDeploymentLocked() || m.canDeployLocked() != nil {
		t.Fatal("resident SSH node did not use the idle-aware updater")
	}
}

func TestLinkedDeployCapabilities(t *testing.T) {
	hubNodeBinary(t, "linux", "amd64", "new-build")
	for _, kind := range []string{kindLink, kindService} {
		t.Run(kind, func(t *testing.T) {
			_, m, _, _ := linkedDeployFixture(t, kind)
			m.info.NodeUpdate = false
			if s := m.snapshot(); s.CanDeploy == nil || *s.CanDeploy || !strings.Contains(s.DeployReason, "升级一次") || s.DeployNoPackage {
				t.Fatalf("old node: %+v", s) // the node itself blocks the update, not a missing package (#10566)
			}
			if err := m.startDeploy(); err == nil || !strings.Contains(err.Error(), "升级一次") {
				t.Fatalf("old node start: %v", err)
			}
			// No build for its platform either: the node's own block still decides (#10566).
			arch := m.info.Arch
			m.info.Arch = "mips"
			_, _ = m.d.resolvedTargetKnown(context.Background(), m.info)
			if s := m.snapshot(); *s.CanDeploy || s.DeployNoPackage || !strings.Contains(s.DeployReason, "升级一次") {
				t.Fatalf("old node, no build either: %+v", s)
			}
			m.info.Arch = arch
			m.info.NodeUpdate = true
			if s := m.snapshot(); s.CanDeploy == nil || !*s.CanDeploy || s.DeployNoPackage {
				t.Fatalf("capable node: %+v", s)
			}
			m.online = false
			if s := m.snapshot(); *s.CanDeploy || !strings.Contains(s.DeployReason, "不在线") {
				t.Fatalf("offline node: %+v", s)
			}
		})
	}
}

func TestLinkedDeployAbortOnBadAcknowledgment(t *testing.T) {
	_, m, n, bin := linkedDeployFixture(t, kindLink)
	n.badOffset = true
	record := nodeDeployRecord{Target: "new-build", State: "queued"}
	if err := m.performRPCDeployment(context.Background(), bin, &record); err == nil || !strings.Contains(err.Error(), "传输位置") {
		t.Fatalf("error = %v", err)
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.aborts != 1 || n.commits != 0 || n.confirms != 0 {
		t.Fatalf("aborts=%d commits=%d confirms=%d", n.aborts, n.commits, n.confirms)
	}
}

func TestLinkedDeployWaitsAgainWhenCommitBecomesBusy(t *testing.T) {
	// Measure the retry deadline on the protocol clock, independent of host scheduling.
	synctest.Test(t, func(t *testing.T) {
		_, m, n, bin := linkedDeployFixture(t, kindLink)
		n.busyCommit = true
		record := nodeDeployRecord{Target: "new-build", State: "queued"}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		started := time.Now()
		if err := m.performRPCDeployment(ctx, bin, &record); err != nil {
			t.Fatal(err)
		}
		if elapsed := time.Since(started); elapsed < m.deployRetry {
			t.Fatalf("retried after %v, want at least %v", elapsed, m.deployRetry)
		}
		n.mu.Lock()
		defer n.mu.Unlock()
		if n.begin != 2 || n.commits != 2 || n.aborts != 1 || n.confirms != 1 {
			t.Fatalf("begin=%d commits=%d aborts=%d confirms=%d", n.begin, n.commits, n.aborts, n.confirms)
		}
	})
}

func TestLinkedDeployDoesNotTransferWhileBusy(t *testing.T) {
	_, m, n, bin := linkedDeployFixture(t, kindLink)
	n.busySession = true
	record := nodeDeployRecord{Target: "new-build", State: "queued"}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	if err := m.performRPCDeployment(ctx, bin, &record); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v", err)
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.begin != 0 || n.commits != 0 {
		t.Fatal("updated a busy node")
	}
}

func TestLinkedDeployDoesNotTreatFailedInventoryAsIdle(t *testing.T) {
	_, m, n, bin := linkedDeployFixture(t, kindLink)
	n.sessionErr = errors.New("inventory unavailable")
	record := nodeDeployRecord{Target: "new-build", State: "queued"}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := m.performRPCDeployment(ctx, bin, &record); err == nil {
		t.Fatal("failed inventory allowed deployment")
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.begin != 0 || n.commits != 0 {
		t.Fatal("updated a node without authoritative inventory")
	}
}

func TestLinkedDeployRequiresTargetVersion(t *testing.T) {
	_, m, n, bin := linkedDeployFixture(t, kindLink)
	n.stayOld, n.committed = true, make(chan struct{})
	record := nodeDeployRecord{Target: "new-build", State: "queued"}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	go func() {
		select {
		case <-n.committed:
			cancel() // transfer completed, but the old version never became the target
		case <-ctx.Done():
		}
	}()
	if err := m.performRPCDeployment(ctx, bin, &record); !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v", err)
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.commits != 1 || n.confirms != 0 {
		t.Fatalf("commits=%d confirms=%d", n.commits, n.confirms)
	}
}

func TestLinkedDeployStopsStaleDesiredVersion(t *testing.T) {
	h, m, n, _ := linkedDeployFixture(t, kindLink)
	h.opts.Store = newMemStore()
	if err := m.saveDeployRecord(context.Background(), nodeDeployRecord{Target: "previous-hub-build", State: "queued"}); err != nil {
		t.Fatal(err)
	}
	m.nodeUpdateConnected(context.Background(), m.peer, m.info)
	if s := m.snapshot(); s.Deploying || !strings.Contains(s.DeployError, "hub 版本已变化") {
		t.Fatalf("snapshot: %+v", s)
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.begin != 0 {
		t.Fatal("started a stale update")
	}
}

func TestLinkedDeployWaitsForBackgroundTasks(t *testing.T) {
	_, m, n, bin := linkedDeployFixture(t, kindLink)
	n.background = true
	record := nodeDeployRecord{Target: "new-build", State: "queued"}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	if err := m.performRPCDeployment(ctx, bin, &record); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v", err)
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.begin != 0 {
		t.Fatal("transferred while a background task was running")
	}
}

func TestLinkedDeployPersistsRejectedInstallation(t *testing.T) {
	h, m, n, bin := linkedDeployFixture(t, kindService)
	h.opts.Store = newMemStore()
	n.installErr = &rpc.Error{Code: "invalid_update", Message: "binary self-check failed"}
	record := nodeDeployRecord{Target: h.hubVersion(), State: "queued"}
	m.runRPCDeployment(context.Background(), nodePackage{Version: record.Target, path: bin}, record)
	var saved nodeDeployRecord
	_, err := h.opts.Store.Setting(context.Background(), m.deployRecordKey(), &saved)
	if err != nil || saved.State != "failed" || !strings.Contains(saved.Error, "binary self-check failed") {
		t.Fatalf("record=%+v error=%v", saved, err)
	}
	if s := m.snapshot(); s.Deploying || s.DeployError == "" || s.NodeVersion != "old-build" {
		t.Fatalf("snapshot=%+v", s)
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.confirms != 0 || n.aborts != 1 {
		t.Fatalf("confirms=%d aborts=%d", n.confirms, n.aborts)
	}
}

func TestLinkedDeployDoesNotRepeatRolledBackInstall(t *testing.T) {
	h, m, n, _ := linkedDeployFixture(t, kindLink)
	h.opts.Store = newMemStore()
	if err := m.saveDeployRecord(context.Background(), nodeDeployRecord{Target: h.hubVersion(), State: "queued", Phase: "confirming"}); err != nil {
		t.Fatal(err)
	}
	m.nodeUpdateConnected(context.Background(), m.peer, m.info)
	if s := m.snapshot(); s.Deploying || !strings.Contains(s.DeployError, "可能已回滚") {
		t.Fatalf("snapshot=%+v", s)
	}
	var saved nodeDeployRecord
	_, _ = h.opts.Store.Setting(context.Background(), m.deployRecordKey(), &saved)
	if saved.State != "failed" {
		t.Fatalf("record=%+v", saved)
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.begin != 0 {
		t.Fatal("automatically installed a possibly rolled-back build again")
	}
}

// The hub updated itself while a computer still held the build before it: that build is carried through and confirmed,
// or its node would roll it back, and then the computer gets the hub's.
func TestAStagedBuildIsFinishedBeforeTheHubsNewerOne(t *testing.T) {
	hubNodeBinary(t, "linux", "amd64", "new-build")
	h, m, n, _ := linkedDeployFixture(t, kindLink)
	ctx := context.Background()
	m.mu.Lock()
	m.info.Capabilities = []string{nodeproto.NodeUpdate}
	m.mu.Unlock()
	if err := m.saveDeployRecord(ctx, nodeDeployRecord{Target: "mid-build", State: "queued", Phase: "pending_reload"}); err != nil {
		t.Fatal(err)
	}
	hubs, err := os.ReadFile(filepath.Join(os.Getenv("PERSONA_NODE_BINARIES"), "personad-linux-amd64"))
	if err != nil {
		t.Fatal(err)
	}
	n.mu.Lock()
	n.target, n.expected = "mid-build", hubs
	n.mu.Unlock()
	run, err := m.startDeployOf(true)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-run.staged:
	default:
		t.Fatal("the staged build is not under way again")
	}
	n.mu.Lock()
	begun := n.begin
	n.mu.Unlock()
	if record := m.stagedRecord(); begun != 0 || record == nil || record.Target != "mid-build" {
		t.Fatalf("the hub's build took the staged one's place: begin=%d record=%+v", begun, record)
	}
	m.mu.Lock()
	m.info.Version = "mid-build" // its own work ended and it runs what it held
	m.mu.Unlock()
	select {
	case <-run.done:
	case <-time.After(10 * time.Second):
		t.Fatal("the staged build was never confirmed")
	}
	soaked(t, h) // the automatic update then sends the hub's
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		n.mu.Lock()
		confirms, begun := n.confirms, n.begin
		n.mu.Unlock()
		if confirms > 0 && begun > 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("confirms=%d transfers of the hub's build=%d, want both", confirms, begun)
		}
	}
}

// The lifecycle hooks hear each kept step of a computer's update once (a phase written again is not a step), its failure
// with the error.
func TestEachStepOfANodeUpdateReachesTheHooks(t *testing.T) {
	for _, fail := range []bool{false, true} {
		h, m, n, bin := linkedDeployFixture(t, kindService)
		var steps []string
		h.opts.NodeUpgrade = func(machine string, s hookwire.NodeUpgradePayload) {
			if machine != "example-node" || s.Version != h.hubVersion() || (s.Error != "") != (s.State == "failed") {
				t.Errorf("step of %s: %+v", machine, s)
			}
			steps = append(steps, strings.TrimSpace(s.State+" "+s.Phase))
		}
		want := []string{"queued waiting_idle", "queued transferring", "queued restarting", "queued confirming", "succeeded"}
		if fail {
			n.installErr = &rpc.Error{Code: "invalid_update", Message: "binary self-check failed"}
			want = []string{"queued waiting_idle", "queued transferring", "queued restarting", "failed"}
		}
		record := nodeDeployRecord{Target: h.hubVersion(), State: "queued", Phase: "waiting_idle"}
		if err := m.saveDeployRecord(t.Context(), record); err != nil { // as a start does, before the run
			t.Fatal(err)
		}
		m.runRPCDeployment(t.Context(), nodePackage{Version: record.Target, path: bin}, record)
		if !slices.Equal(steps, want) {
			t.Fatalf("fail %v: %q, want %q", fail, steps, want)
		}
	}
}
