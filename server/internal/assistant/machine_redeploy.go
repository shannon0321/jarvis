package assistant

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/shannon0321/jarvis/server/internal/assistant/machinedeploy"
)

func (s *Service) toolMachineRedeploy(ctx context.Context, currentMachine string, args json.RawMessage) (string, error) {
	var a struct {
		Machine string `json:"machine"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return "", err
	}
	var listed struct {
		Devices  []Device `json:"devices"`
		Complete bool     `json:"complete"`
	}
	if err := s.call(ctx, DeviceAll, DeviceDevicesList, map[string]any{}, &listed); err != nil {
		return "", fmt.Errorf("machine list unavailable: %w", err)
	}
	ids, names := make([]string, len(listed.Devices)), make([]string, len(listed.Devices))
	for i, machine := range listed.Devices {
		ids[i], names[i] = machine.ID, machine.Name
	}
	i, err := machinedeploy.Target(a.Machine, ids, names, listed.Complete)
	if err != nil {
		return "", err
	}
	target := listed.Devices[i]
	return machinedeploy.Run(ctx, s.physicalDevices(), target.ID, target.Name, s.physicalSameMachine(target.ID, currentMachine))
}
