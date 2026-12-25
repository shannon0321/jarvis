package devices

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/devices/deployment"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/update"
)

// Redeploying a node from the hub (POST /api/v1/machines/{id}/deploy, the button where a machine is not the hub's
// build): deploy.sh leaves every node binary of the build it deployed on the hub machine
// (~/.persona/bin/nodes/personad-<os>-<arch>, and persona-node-<os>-<arch> with its .version), and the manager fetches
// the release's where the hub has none (packages.go). SSH can stage the build
// for an older node. Activation belongs to the resident watcher.

func nodeBinaryDir() string { return identity.NodeBinaryDir() }

// isPersonaNodeBuild: bin is a persona-node build (packages.go picked it: the node binary dir's, or the release's in
// the cache), which the deploy script never puts where personad is.
func isPersonaNodeBuild(bin string) bool {
	return strings.HasPrefix(filepath.Base(bin), nodeproto.ProgramPersonaNode+"-")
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

// errFallbackOnRedeploy: an update the manager makes by itself found a fallback build (the newest release, another
// version than the hub's), which only an explicit Redeploy sends.
var errFallbackOnRedeploy = errors.New("a fallback build is sent only on Redeploy")

var errAutoNodeUpdatesDisabled = errors.New("automatic node upgrades are disabled")

// deployRun is one deployment's private completion signal. Its error is written before done closes and never
// overwritten by a later deployment.
type deployRun struct {
	done   chan struct{}
	staged chan struct{}
	err    error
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
	m.deployRun = &deployRun{done: make(chan struct{}), staged: make(chan struct{})}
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

// startAutoDeploy is startDeploy for the updates the manager makes by itself (a machine back on another build, the
// update after the hub's): only a build of the hub's own version goes, the hub's or its release's; a fallback build
// is left to Redeploy (errFallbackOnRedeploy), as nobody chose to run another version than the hub's.
func (m *Machine) startAutoDeploy() error {
	_, err := m.startDeployOf(true)
	return err
}

func (m *Machine) startDeployOf(auto bool) (*deployRun, error) {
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
	pkg, err := m.d.nodePackageFor(lookup, info.OS, info.Arch, info.Program)
	cancel()
	m.d.changed() // what the machine should run may be another build now
	if err != nil {
		return nil, err
	}
	if auto && pkg.Fallback {
		return nil, errFallbackOnRedeploy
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
			err = m.deploy(ctx, bin)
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
			m.saveDeployOutcome(ctx, target, err)
			if err == nil {
				go m.updateOnConnect(ctx)
			}
		}
		m.d.changed()
	}()
	return run, nil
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

// waitStagedSSH ends once the machine runs the staged build, or the hub's own: a hub that moved on while the machine was
// still busy has its build put over the staged one, which then never runs.
func (m *Machine) waitStagedSSH(ctx context.Context, target string) error {
	return deployment.Wait(ctx, nil, func() (bool, error) {
		m.mu.Lock()
		defer m.mu.Unlock()
		v := m.info.Version
		return m.online && v != "" && (v == target || v == m.d.hubVersion()), nil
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
			m.saveDeployOutcome(ctx, record.Target, nil)
			go m.updateOnConnect(ctx) // the hub may have moved on while this build waited
		}
		m.d.changed()
	}()
}

// updateNodeWait bounds how long updateNodes stays with one machine: a deploy gives up after 15 minutes, but an older
// node first waits for its Agents.
const updateNodeWait = 16 * time.Minute

// updateNodes redeploys each connected machine whose node is not the hub's build, one at a time, and queues the
// update of an offline one reached over its link or connector (devices.update_nodes: the hub updated itself and put
// the release's node binaries where "Redeploy" takes them).
func (d *Devices) updateNodes(ctx context.Context) {
	if !d.config().AutoUpdateNodes {
		return
	}
	for _, m := range d.machinesNow() {
		m.mu.Lock()
		local, online, info := m.cfg.Kind == "local", m.online, m.info
		offlineLinked := !m.online && m.rpcDeploymentLocked()
		m.mu.Unlock()
		if offlineLinked {
			if err := m.queueOfflineNodeUpdate(ctx); err != nil {
				d.logf("update: [%s] queue node update: %v", m.cfg.ID, err)
			}
			continue
		}
		if local || !online {
			continue
		}
		// The build its platform resolves to (the hub's, or the newest release this manager drives); not known while
		// the release site is away, and then left alone. A fallback build is offered, sent only on Redeploy.
		pkg, known := d.resolvedPackageKnown(ctx, info)
		if !known || !buildDiffers(pkg.Version, info.Version) {
			continue
		}
		if pkg.Fallback {
			d.logf("update: [%s] node %s is not build %s, a fallback (not the hub's version): sent only on Redeploy", m.cfg.ID, info.Version, pkg.Version)
			continue
		}
		run, err := m.startDeployOf(true)
		if err != nil {
			d.logf("update: [%s] %v", m.cfg.ID, err)
			continue
		}
		wait := time.NewTimer(updateNodeWait)
		select {
		case <-run.done:
		case <-run.staged: // it activates as its own work ends; the next machine does not wait for that
		case <-wait.C:
		case <-ctx.Done():
		}
		wait.Stop()
		if ctx.Err() != nil {
			return
		}
	}
}

// updateOnConnect gives a machine that comes back on another node build the hub's own (conn.go serve has just
// connected it). Only a hub that updates itself asks the manager to redeploy (selfupdate.go confirm ->
// devices.update_nodes); scripts/deploy/deploy.sh writes the hub's binaries where Redeploy takes them and restarts
// the hub, which is a plain start, so a machine that was asleep then, or that it could not reach, kept the old
// node: serve only logged the mismatch and the machine showed the version mismatch until someone pressed Redeploy.
//
// The hub's own machine is updated so too, also when the hub comes back on another build (Configure): only through its
// resident's staged update, never a restart of a node that cannot stage.
//
// One attempt per machine and build: its outcome is kept (node.deploy.<id>, so it is known again after a hub
// restart) and a build that failed (the machine unreachable, a node that cannot run it, one that rolled back after
// a failed start) is not sent again on every reconnect. Redeploy still tries. When that record cannot be read it
// does not deploy either: it could not record the outcome, so a flapping machine would get a transfer per reconnect.
func (m *Machine) updateOnConnect(ctx context.Context) {
	if !m.d.config().AutoUpdateNodes {
		return
	}
	m.mu.Lock()
	online, deploying, info := m.online, m.deploying, m.info
	m.mu.Unlock()
	// The hub's own machine takes the hub's build only from a resident that stages it, activating it once its host's
	// own work ends: a hub switch leaves that machine's node image as it was.
	if m.cfg.Kind == "local" && !stagesWhileBusy(info) || m.d.hubVersion() == "" || !online || deploying {
		return
	}
	if m.d.linkSwitchUnfinished(m.cfg.ID) { // nothing recorded: the next connection after the switch looks again
		return
	}
	// The hub's build, or the release's its platform resolves to. Not known while the release site is away: nothing is
	// sent or recorded then (a queued update waits too), and the next connection looks again.
	pkg, known := m.d.resolvedPackageKnown(ctx, info)
	if !known {
		m.d.logf("[%s] node %s: which build it should run is not known now (the release site does not answer)", m.cfg.ID, info.Version)
		return
	}
	version := pkg.Version
	if skew := info.RunnerSkew(version); !nodeMismatch(version, info) || skew != nil && skew.Installed == skew.Target {
		return // its node is that build, or has it installed already
	}
	if pkg.Fallback {
		// Another version than the hub's: offered on the machine's card, sent only when someone chooses Redeploy.
		m.d.logf("[%s] node %s is not build %s, a fallback (not the hub's version): sent only on Redeploy", m.cfg.ID, info.Version, version)
		return
	}
	if m.d.opts.Store != nil {
		var record nodeDeployRecord
		found, err := m.d.opts.Store.Setting(ctx, m.deployRecordKey(), &record)
		switch {
		case err != nil:
			m.d.logf("[%s] read the last node update: %v", m.cfg.ID, err)
			return
		case found && record.Target == version:
			if record.State == "failed" {
				m.mu.Lock()
				changed := !m.deploying && m.deployErr != record.Error
				if changed {
					m.deployErr = record.Error
				}
				m.mu.Unlock()
				if changed {
					m.d.changed()
				}
			}
			return // this build was tried already: a queued one continues in nodeUpdateConnected, a failed one waits for Redeploy
		}
	}
	m.d.logf("[%s] node %s is not build %s: send it that", m.cfg.ID, info.Version, version)
	if err := m.startAutoDeploy(); errors.Is(err, errFallbackOnRedeploy) {
		m.d.logf("[%s] build %s turned out a fallback: sent only on Redeploy", m.cfg.ID, version)
	} else if err != nil {
		m.d.logf("[%s] update: %v", m.cfg.ID, err)
		// the reason stays on the machine's card, as a failed Redeploy's does
		m.mu.Lock()
		m.deployErr = err.Error()
		m.mu.Unlock()
		m.d.changed()
		m.saveDeployOutcome(ctx, version, err)
	}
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
	if m.cfg.Kind == "local" {
		return info.RunnerSkew(d.hubVersion())
	}
	return info.RunnerSkew(d.nodeTarget(info))
}

// StageRunnerBuild is the update the manager makes by itself on a connection (updateOnConnect), for a task about to
// start on machine id's runner of an older build: the same setting, record and resident checks hold. It reports
// whether a deployment to the machine is under way.
func (d *Devices) StageRunnerBuild(ctx context.Context, id string) bool {
	m := d.machineByID(id)
	if m == nil {
		return false
	}
	m.updateOnConnect(ctx)
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.deploying
}

// saveDeployOutcome keeps what came of a deploy over ssh or tailcat (the update protocol saves its own,
// deploy_rpc.go), so updateOnConnect does not send a machine the same build again on every reconnect.
func (m *Machine) saveDeployOutcome(ctx context.Context, target string, err error) {
	if target == "" {
		return
	}
	record := nodeDeployRecord{Target: target, State: "succeeded", At: time.Now().UTC()}
	if err != nil {
		record.State, record.Error = "failed", err.Error()
	}
	if saveErr := m.saveDeployRecord(ctx, record); saveErr != nil {
		m.d.logf("[%s] save node deployment: %v", m.cfg.ID, saveErr)
	}
}
