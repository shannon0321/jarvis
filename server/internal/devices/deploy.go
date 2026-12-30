package devices

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/devices/deployment"
	"github.com/shannon0321/jarvis/server/internal/devices/rollout"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
	"github.com/shannon0321/jarvis/server/internal/update"
)

// Redeploying a node from the hub (POST /api/v1/machines/{id}/deploy, the button where a machine is not the hub's
// build): deploy.sh leaves every node binary of the build it deployed on the hub machine
// (~/.persona/bin/nodes/personad-<os>-<arch>, and persona-node-<os>-<arch> with its .version), and the manager fetches
// the release's where the hub has none (packages.go). SSH can stage the build
// for an older node. Activation belongs to the resident watcher.

func nodeBinaryDir() string { return identity.NodeBinaryDir() }

// isPersonaNodeBuild recognizes the installed role and its packaged filename.
func isPersonaNodeBuild(bin string) bool {
	return update.IsDeviceFile(bin) || strings.HasPrefix(filepath.Base(bin), nodeproto.ProgramPersonaNode+"-")
}

// deviceNode identifies a device's own executable path for SSH deployment, including paths that hold personad
// from an earlier deployment.
func deviceNode(info proto.NodeInfo) bool {
	return info.Program == nodeproto.ProgramPersonaNode || (info.Executable != "" && update.IsDeviceFile(info.Executable))
}

// remoteTarget is the file an ssh deploy of bin replaces on the machine: the device's own file for a node that runs
// from it (whichever build goes there), never personad's for a persona-node build, else remote_bin.
func remoteTarget(cfg MachineConfig, info proto.NodeInfo, bin string) string {
	if deviceNode(info) && info.Executable != "" {
		return info.Executable
	}
	if isPersonaNodeBuild(bin) {
		return "~/.persona/bin/" + nodeproto.ProgramPersonaNode
	}
	if cfg.RemoteBin != "" {
		return cfg.RemoteBin
	}
	return defaultRemoteBin
}

var errFallbackOnRedeploy = errors.New("automatic update requires the selected node generation")

var errAutoNodeUpdatesDisabled = errors.New("automatic node upgrades are disabled")

// deployRun is one deployment's private completion signal. Its error is written before done closes and never
// overwritten by a later deployment.
type deployRun struct {
	done      chan struct{}
	staged    chan struct{}
	err       error
	delivered bool // the node has the build: what fails now is not its going away (deploy_rpc.go deploymentPhase)
}

// RedeployStatus returns once the staging boundary is known. Legacy peers that
// require idle before accepting a transfer return a queued receipt immediately.
func (d *Devices) RedeployStatus(ctx context.Context, id string) (proto.NodeDeploymentReceipt, error) {
	m := d.machineByID(id)
	if m == nil {
		return proto.NodeDeploymentReceipt{}, errUnknownMachine
	}
	m.mu.Lock()
	waitForStage := !m.rpcDeploymentLocked() || slices.Contains(m.info.Capabilities, nodeproto.NodeUpdateStage)
	m.mu.Unlock()
	run, err := m.startDeployOf(false)
	if err != nil {
		return proto.NodeDeploymentReceipt{}, err
	}
	if !waitForStage {
		return m.deployReceipt("queued"), nil
	}
	select {
	case <-run.done:
		return m.deployReceipt("active"), run.err
	case <-run.staged:
		select {
		case <-run.done:
			return m.deployReceipt("active"), run.err
		default:
			return m.deployReceipt("pending_reload"), nil
		}
	case <-ctx.Done():
		return proto.NodeDeploymentReceipt{}, ctx.Err()
	}
}

func (m *Machine) deployReceipt(state string) proto.NodeDeploymentReceipt {
	m.mu.Lock()
	defer m.mu.Unlock()
	return proto.NodeDeploymentReceipt{Machine: m.cfg.ID, State: state, ActiveAgents: m.deployActiveAgentsLocked()}
}

func (m *Machine) deployActiveAgentsLocked() *int {
	if !m.online || !m.sessionsListed {
		return nil
	}
	return deployment.ActiveCount(m.sessions)
}

// Redeploy starts the same explicit deployment as the app's Redeploy route and waits for its outcome. Canceling the
// caller stops only the wait: the deployment keeps its own manager context and machine-card state.
func (d *Devices) Redeploy(ctx context.Context, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m := d.machineByID(id)
	if m == nil {
		return errUnknownMachine
	}
	run, err := m.startDeployOf(false)
	if err != nil {
		return err
	}
	return m.waitDeploy(ctx, run)
}

// StageRedeploy durably queues a checked resident package without awaiting activation.
func (d *Devices) StageRedeploy(ctx context.Context, id string) error {
	m := d.machineByID(id)
	if m == nil {
		return errUnknownMachine
	}
	m.mu.Lock()
	resident := m.info.NodeUpdate && nodeHas(m.info, nodeproto.NodeUpdate)
	m.mu.Unlock()
	if !resident {
		return i18n.Err("hub-machine.deploy_upgrade_first")
	}
	_, err := m.startDeployOf(false)
	return err
}

func (m *Machine) waitDeploy(ctx context.Context, run *deployRun) error {
	if run == nil {
		return errors.New("redeploy is running but its result cannot be awaited")
	}
	select {
	case <-run.done:
		return run.err
	case <-ctx.Done():
		select {
		case <-run.done:
			return run.err
		default:
		}
		return fmt.Errorf("redeploy is still running; its result is not confirmed: %w", ctx.Err())
	}
}

// beginDeployLocked starts one outcome wait for every caller that joins this deployment.
func (m *Machine) beginDeployLocked(phase string) *deployRun {
	m.deploying, m.deployErr, m.deployPhase = true, "", phase
	m.deployRun = &deployRun{done: make(chan struct{}), staged: make(chan struct{}), delivered: phase == "pending_reload"}
	return m.deployRun
}

func (m *Machine) endDeployLocked(err error) {
	m.deploying, m.deployPhase = false, ""
	if m.deployRun != nil {
		m.deployRun.err = err
		close(m.deployRun.done)
		m.deployRun = nil
	}
}

// startDeploy checks a deploy can start and runs it in the background; the machine list shows its progress. It is the
// explicit Redeploy: any build the node's platform resolves to goes, a fallback too.
func (m *Machine) startDeploy() error {
	_, err := m.startDeployOf(false)
	return err
}

// startDeployOf joins an existing deployment or selects a package for the
// connected node. Automatic updates pin the generation that finished soaking.
func (m *Machine) startDeployOf(auto bool) (*deployRun, error) {
	return m.deployTarget(auto, "")
}

func (m *Machine) deployTarget(auto bool, expected string) (*deployRun, error) {
	if auto && !m.d.config().AutoUpdateNodes {
		return nil, errAutoNodeUpdatesDisabled
	}
	if m.d.linkSwitchUnfinished(m.cfg.ID) { // the switch replaces the node's connection and may install its service
		return nil, errLinkSwitchDeploy
	}
	m.mu.Lock()
	if m.deploying {
		run := m.deployRun
		m.mu.Unlock()
		return run, nil
	}
	blocked := m.canDeployLocked()
	info, linked := m.info, m.rpcDeploymentLocked()
	m.mu.Unlock()
	if blocked != nil {
		return nil, blocked
	}
	// The build for its platform and kind of program (packages.go): looked up afresh, a release's manifest at most.
	lookup, cancel := context.WithTimeout(m.d.deployContext(), packageLookup)
	key := m.d.packageKey(info.OS, info.Arch, info.Program)
	pkg, err := m.d.lookupShared(lookup, key)
	cancel()
	m.d.changed() // what the machine should run may be another build now
	if err != nil {
		return nil, err
	}
	if auto {
		if err := m.checkAutoPackage(key, pkg, expected, false); err != nil {
			return nil, err
		}
	}
	if linked {
		if staged := m.stagedRecord(); staged != nil {
			return m.startRPCDeploymentRun(nodePackage{Version: staged.Target}, staged)
		}
		return m.startRPCDeploymentRun(pkg, nil)
	}
	m.mu.Lock()
	if m.deploying {
		run := m.deployRun
		m.mu.Unlock()
		return run, nil
	}
	run := m.beginDeployLocked("transferring")
	m.mu.Unlock()
	m.d.changed()
	target := pkg.Version
	go func() {
		ctx := m.d.deployContext()
		bin, err := m.d.fetchPackage(ctx, pkg) // a release's: downloaded and checked first (still "transferring")
		if err == nil {
			err = m.stagePackage(ctx, bin, pkg.file.BinarySHA256)
		}
		if err == nil {
			record := nodeDeployRecord{Target: target, State: "queued", Fallback: pkg.Fallback}
			err = m.deploymentPhase(ctx, &record, "pending_reload")
			if err == nil {
				err = m.waitStagedSSH(ctx, target)
			}
		}
		m.mu.Lock()
		m.endDeployLocked(err)
		if err != nil {
			m.deployErr = err.Error()
		}
		m.mu.Unlock()
		if err != nil {
			m.d.logf("[%s] deploy: %v", m.cfg.ID, err)
		} else {
			m.d.logf("[%s] deployed build %s", m.cfg.ID, target)
		}
		if ctx.Err() == nil {
			m.saveDeployOutcome(ctx, target, run.delivered, err)
			if err == nil {
				m.d.rollout.Nudge()
			}
		}
		m.d.changed()
	}()
	return run, nil
}

// checkAutoPackage rechecks policy and the exact selection after lookup,
// including an unsent transfer recovered from a deployment record.
func (m *Machine) checkAutoPackage(key packageKey, pkg nodePackage, expected string, allowFallback bool) error {
	m.mu.Lock()
	current := m.info
	m.mu.Unlock()
	now := m.d.packageKey(current.OS, current.Arch, current.Program)
	if !m.d.config().AutoUpdateNodes {
		return errAutoNodeUpdatesDisabled
	}
	if now != key || expected != "" && pkg.Version != expected {
		return errFallbackOnRedeploy
	}
	if pkg.Fallback {
		if !allowFallback {
			return errFallbackOnRedeploy
		}
	} else if pkg.Version != now.desired() {
		return errFallbackOnRedeploy
	}
	return nil
}

// stagePackage gives the path-based SSH uploader a private copy of exactly
// the selected bytes. A replacement at the published path cannot change it.
func (m *Machine) stagePackage(ctx context.Context, bin, digest string) error {
	if digest == "" {
		return m.deploy(ctx, bin)
	}
	src, err := os.Open(bin)
	if err != nil {
		return err
	}
	defer src.Close()
	dir, err := os.MkdirTemp("", "persona-node-stage-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	stage := filepath.Join(dir, filepath.Base(bin))
	dst, err := os.Create(stage)
	if err != nil {
		return err
	}
	hash := sha256.New()
	_, err = io.Copy(io.MultiWriter(dst, hash), src)
	if closeErr := dst.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if hex.EncodeToString(hash.Sum(nil)) != digest {
		return i18n.Err("devices-deploy.hub_changed")
	}
	return m.deploy(ctx, stage)
}

// deploy stages bin and leaves the live process and transport in place.
func (m *Machine) deploy(ctx context.Context, bin string) error {
	m.mu.Lock()
	via := m.via
	m.mu.Unlock()
	if via == "tailcat" { // no ssh to it now: the node takes the binary over tailcat itself
		return i18n.Err("hub-machine.deploy_upgrade_first")
	}
	m.mu.Lock()
	remote := remoteTarget(m.cfg, m.info, bin)
	m.mu.Unlock()
	host := m.cfg.SSHHost
	if host == "" {
		host = m.cfg.ID
	}
	return deployment.StageSSH(ctx, host, remote, bin, isPersonaNodeBuild(bin) && !update.IsDeviceFile(remote))
}

// waitStagedSSH accepts the staged build or its successor for this node.
func (m *Machine) waitStagedSSH(ctx context.Context, target string) error {
	return deployment.Wait(ctx, nil, func() (bool, error) {
		m.mu.Lock()
		info, online := m.info, m.online
		m.mu.Unlock()
		return online && info.Version != "" && (info.Version == target || info.Version == m.d.packageKey(info.OS, info.Arch, info.Program).desired()), nil
	})
}

func (m *Machine) resumeStagedSSH(record nodeDeployRecord) {
	m.mu.Lock()
	if m.deploying {
		m.mu.Unlock()
		return
	}
	run := m.beginDeployLocked("pending_reload")
	close(run.staged)
	m.mu.Unlock()
	m.d.changed()
	go func() {
		ctx := m.d.deployContext()
		err := m.waitStagedSSH(ctx, record.Target)
		m.mu.Lock()
		m.endDeployLocked(err)
		m.mu.Unlock()
		if err == nil {
			m.saveDeployOutcome(ctx, record.Target, true, nil)
			m.d.rollout.Nudge() // the hub may have moved on while this build waited
		}
		m.d.changed()
	}()
}

// stagesWhileBusy: info's node is a resident that stages an update while its host has work (nodeproto.NodeUpdateStage).
func stagesWhileBusy(info proto.NodeInfo) bool {
	return info.NodeUpdate && nodeHas(info, nodeproto.NodeUpdate) && slices.Contains(info.Capabilities, nodeproto.NodeUpdateStage)
}

// RunnerSkew is machine id's runners against the build it should run (MachineResources' target): nil when it is not
// connected, or its node does not report its runners (proto.NodeInfo.RunnerSkew).
func (d *Devices) RunnerSkew(id string) *proto.RunnerSkew {
	m := d.machineByID(id)
	if m == nil {
		return nil
	}
	m.mu.Lock()
	info, online := m.info, m.online
	m.mu.Unlock()
	if !online {
		return nil
	}
	return info.RunnerSkew(d.nodeTarget(info))
}

// Updating reports whether a build is on its way to machine id: what a task that just started on a runner of an older
// build says of it (assistant/machinedeploy). Nothing is sent for it: the automatic update goes by the rollout.
func (d *Devices) Updating(id string) bool {
	m := d.machineByID(id)
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.deploying
}

// saveDeployOutcome keeps what came of a deploy over ssh or tailcat (the update protocol saves its own,
// deploy_rpc.go), for the next connection and the rollout.
func (m *Machine) saveDeployOutcome(ctx context.Context, target string, delivered bool, err error) {
	if target == "" {
		return
	}
	record := nodeDeployRecord{Target: target, State: "succeeded", Delivered: delivered, At: time.Now().UTC()}
	if err != nil {
		record.State, record.Error = "failed", err.Error()
	}
	if saveErr := m.saveDeployRecord(ctx, record); saveErr != nil {
		m.d.logf("[%s] save node deployment: %v", m.cfg.ID, saveErr)
	}
}

// ---- the automatic update (devices/rollout) ----

// nodeFleet is the computers as the automatic update sees and updates them.
type nodeFleet struct{ d *Devices }

func (f nodeFleet) Release() ([]rollout.Computer, bool) {
	if !f.d.config().AutoUpdateNodes {
		return nil, false
	}
	return f.Computers(), true
}

// Computers are the owner's computers as listed, the hub's own first; one waiting to be confirmed is none yet.
func (f nodeFleet) Computers() []rollout.Computer {
	cfg := f.d.config()
	source := f.d.sourceState()
	var out []rollout.Computer
	for _, m := range f.d.machinesNow() {
		if slices.Contains(cfg.Pending, m.cfg.ID) {
			continue
		}
		m.mu.Lock()
		name, online, info := m.name(), m.online, m.info
		m.mu.Unlock()
		hub := m.cfg.Kind == "local" && !m.derived
		c := rollout.Computer{ID: m.cfg.ID, Name: name, Online: online, Version: info.Version}
		// Before the handshake there is no platform to which a soak can belong.
		if info.OS != "" && info.Arch != "" {
			k := f.d.keyForSource(source, info.OS, info.Arch, info.Program)
			c.Scope = k.program + "/" + k.goos + "/" + k.arch
			offer, _ := f.d.offer(k)
			c.Target = k.desired()
			c.Current = !buildDiffers(offer, info.Version)
		}
		if hub {
			out = slices.Insert(out, 0, c)
		} else {
			out = append(out, c)
		}
	}
	return out
}

// Update brings machine id to build version: it runs it already, or it has it and runs it when its node can (a
// resident stages while its host works), or it is sent it by the resident update. A build the hub no longer has is
// never sent.
func (f nodeFleet) Update(ctx context.Context, id, version string, before func()) error {
	m := f.d.machineByID(id)
	if m == nil {
		return rollout.ErrNotSent
	}
	for sent := 0; ; {
		m.mu.Lock()
		online, running, run, info := m.online, m.info.Version, m.deployRun, m.info
		left := m.droppedBuild == version && m.dropped >= rolloutDrops
		m.mu.Unlock()
		if online && running == version {
			return nil
		}
		if run != nil { // under way already (a Redeploy, or an update a restart left): what comes of it is this one's
			if err := m.rolloutWait(ctx, run, version); err != nil {
				return err
			}
			continue
		}
		if record := m.deployRecord(ctx); record.Target == version && record.Delivered {
			switch record.State {
			case "failed":
				return errors.New(record.Error)
			case "succeeded": // it ran it, and runs another build now
				return i18n.Err("devices-deploy.rolled_back")
			case "queued": // the node has it: nodeUpdateConnected takes the update up again when it is back
				select {
				case <-ctx.Done():
					return m.rolloutLate(version)
				case <-time.After(m.deployRetry):
				}
				continue
			}
		}
		// The hub's own machine takes a build only from a resident that stages it, activating it once its host's own
		// work ends; an older one updates with the hub.
		if !online || left || !f.d.config().AutoUpdateNodes || m.cfg.Kind == "local" && !stagesWhileBusy(info) || version != f.d.packageKey(info.OS, info.Arch, info.Program).desired() {
			return rollout.ErrNotSent
		}
		if sent == 2 { // the build it had staged, then this one: it still runs another
			return i18n.Err("devices-deploy.rolled_back")
		}
		sent++
		before()
		started, err := m.deployTarget(true, version)
		if err != nil { // nothing reached the node: no build from here for it (the card says why)
			f.d.logf("[%s] automatic update: %v", m.cfg.ID, err)
			return rollout.ErrNotSent
		}
		if err := m.rolloutWait(ctx, started, version); err != nil {
			return err
		}
	}
}

// rolloutDrops is how often the connection may break before a computer has a build, which it is then sent again when
// it is back; after that it is left out of that build (a laptop that wakes for a moment never takes it, and its partial
// upload does not last until it wakes again), for the next one or a Redeploy. It is never a fault: it was away.
const rolloutDrops = 3

// rolloutWait is what run means for the rollout: a computer that went away before it had the build is passed,
// anything else that failed is a fault.
func (m *Machine) rolloutWait(ctx context.Context, run *deployRun, version string) error {
	select {
	case <-run.done:
	case <-ctx.Done():
		return m.rolloutLate(version)
	}
	if run.err == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	// A broken connection may be seen by the transfer before the machine is marked offline.
	if away := !m.online || errors.Is(run.err, rpc.ErrClosed) || errors.Is(run.err, errOffline); !away || run.delivered {
		return run.err
	}
	if m.droppedBuild != version {
		m.dropped, m.droppedBuild = 0, version
	}
	m.dropped++
	return rollout.ErrNotSent
}

// rolloutLate is why the computer does not run version after rollout.UpdateWait.
func (m *Machine) rolloutLate(version string) error {
	m.mu.Lock()
	online, running := m.online, m.info.Version
	m.mu.Unlock()
	if !online {
		return i18n.Err("devices-deploy.rollout_gone")
	}
	wait := i18n.T(i18n.Default, "devices-deploy.minutes", i18n.Args{"count": int(rollout.UpdateWait / time.Minute)})
	return i18n.Err("devices-deploy.rollout_late", i18n.Args{"version": running, "wait": wait})
}

// deployRecord is the machine's last update as kept; the zero record when there is none or it does not read.
func (m *Machine) deployRecord(ctx context.Context) nodeDeployRecord {
	var record nodeDeployRecord
	if m.d.opts.Store == nil {
		return record
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if found, err := m.d.opts.Store.Setting(ctx, m.deployRecordKey(), &record); err != nil || !found {
		return nodeDeployRecord{}
	}
	return record
}

// Questions are the control-plane checks before and after an update. Opening
// a historical workspace can request macOS privacy permission by itself.
func (f nodeFleet) Questions(_ string) []string {
	out := []string{"sessions.list"}
	for _, cli := range devicewire.AgentSettings {
		out = append(out, cli.List)
	}
	return append(out, "launchers.list")
}

var cliNames = map[string]string{"claude": "Claude Code", "codex": "Codex", "agy": "Antigravity"}

// Ask puts a question to machine id's node: nil when it answers, else why not, for the owner.
func (f nodeFleet) Ask(ctx context.Context, id, question string) error {
	m := f.d.machineByID(id)
	if m == nil {
		return errOffline
	}
	var answer struct {
		Sessions []proto.Session `json:"sessions"`
	}
	err := m.call(ctx, question, map[string]any{}, &answer)
	if err == nil {
		return nil
	}
	args := i18n.Args{"err": err.Error()}
	switch {
	case question == "sessions.list":
		return i18n.Err("devices-deploy.rollout_agents", args)
	case question == "launchers.list":
		return i18n.Err("devices-deploy.rollout_launchers", args)
	}
	for _, cli := range devicewire.AgentSettings {
		if cli.List == question {
			args["cli"] = cliNames[cli.CLI]
		}
	}
	return i18n.Err("devices-deploy.rollout_settings", args)
}
