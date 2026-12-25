package node

import (
	"context"
	"encoding/json"
	"os"

	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/node/machdiag"
	"github.com/shannon0321/jarvis/server/internal/node/machine"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func (n *Node) machineService() *machine.Service {
	n.machineOnce.Do(func() {
		n.machine = machine.New(machine.Dependencies{Home: n.home, DataDir: n.dir, LogFile: n.machineLogFile,
			Worktrees: machine.WorktreeDependencies{
				Hosts: machineWorktreeHosts{n}, Agents: machineCheckoutAgents{n},
				GitTimed: gitTimed, GitCommand: gitCmd, VisiblePath: n.visiblePath, WriteFile: writeFileAtomic, Logf: n.logf,
			},
		})
	})
	return n.machine
}

func (n *Node) machineLogFile() string {
	if n.logger != nil {
		if writer, ok := n.logger.Writer().(interface{ Name() string }); ok {
			return writer.Name()
		}
	}
	return ""
}

func machineRPC[P, R any](name methodName, run func(*machine.Service, context.Context, P) (R, error)) {
	nodeRPC(name, func(n *Node, ctx context.Context, p P) (R, error) {
		return run(n.machineService(), ctx, p)
	})
}

func init() {
	machineRPC(proto.MethodMachineNetwork, (*machine.Service).Network)
	machineRPC(proto.MethodMachinePorts, (*machine.Service).Ports)
	machineRPC(proto.MethodMachineProcesses, (*machine.Service).Processes)
	machineRPC(proto.MethodMachineProcessKill, (*machine.Service).ProcessKill)
	nodeRPC(proto.MethodMachineServices, func(n *Node, ctx context.Context, _ json.RawMessage) (proto.MachineServicesReport, error) {
		return n.machineService().Services(ctx)
	})
	machineRPC(proto.MethodMachineServiceLogs, (*machine.Service).ServiceLogsRPC)
	machineRPC(proto.MethodMachineServiceAction, (*machine.Service).ServiceAction)
	nodeRPC(proto.MethodMachineDiagnose, func(_ *Node, ctx context.Context, params json.RawMessage) (any, error) {
		return machdiag.Diagnose(ctx, params)
	})
	nodeRPC(proto.MethodMachineCleanup, func(_ *Node, ctx context.Context, params json.RawMessage) (any, error) {
		return machdiag.Cleanup(ctx, params)
	})
	nodeRPC(proto.MethodMachineStorage, func(n *Node, ctx context.Context, _ json.RawMessage) (proto.MachineStorageReport, error) {
		return n.machineService().Storage(ctx)
	})
	machineRPC(proto.MethodMachineStorageHotspots, (*machine.Service).StorageHotspotsRPC)
	machineRPC(proto.MethodMachineStorageCleanup, (*machine.Service).StorageCleanup)
	machineRPC(proto.MethodMachineToolchain, (*machine.Service).ToolchainRPC)
}

// MachineOps is the read-only local diagnostics API.
type MachineOps struct{ service *machine.Service }

func NewMachineOps() *MachineOps {
	home, _ := os.UserHomeDir()
	dir := identity.HomeDir()
	if dir == "" && home != "" {
		dir = identity.DataDir(home)
	}
	return &MachineOps{service: machine.New(machine.Dependencies{Home: home, DataDir: dir})}
}

func (m *MachineOps) Storage(ctx context.Context) (proto.MachineStorageReport, error) {
	return m.service.Storage(ctx)
}

func (m *MachineOps) StorageHotspots(ctx context.Context, params proto.StorageHotspotsParams) (proto.MachineStorageHotspotsReport, error) {
	return m.service.StorageHotspots(ctx, params)
}

func (m *MachineOps) Toolchain(ctx context.Context, params proto.MachineToolchainParams) (proto.MachineToolchainReport, error) {
	return m.service.Toolchain(ctx, params)
}

func (m *MachineOps) Network(ctx context.Context) (proto.MachineNetworkReport, error) {
	return m.service.Network(ctx, nil)
}

func (m *MachineOps) Ports(ctx context.Context, params proto.MachinePortsParams) (proto.MachinePortsResult, error) {
	return m.service.Ports(ctx, params)
}

func (m *MachineOps) Processes(ctx context.Context, params proto.MachineProcessesParams) (proto.MachineProcessesResult, error) {
	return m.service.Processes(ctx, params)
}

func (m *MachineOps) Services(ctx context.Context) (proto.MachineServicesReport, error) {
	return m.service.Services(ctx)
}

func (m *MachineOps) ServiceLogs(ctx context.Context, params proto.MachineServiceLogsParams) (proto.MachineServiceLogsResult, error) {
	return m.service.ServiceLogs(ctx, params)
}
