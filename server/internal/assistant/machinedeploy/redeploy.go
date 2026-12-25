// Package machinedeploy redeploys a machine's node for the assistant: the machine_redeploy tool, and the hub's build
// staged where a task starts on a runner of an older one.
package machinedeploy

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

type machineRedeployer interface {
	Redeploy(ctx context.Context, id string) error
}

func Run(ctx context.Context, devices any, id, name string, sameMachine bool) (string, error) {
	d, ok := devices.(machineRedeployer)
	if !ok {
		return "", fmt.Errorf("machine redeployment is unavailable")
	}
	if staging, ok := d.(interface {
		RedeployStatus(context.Context, string) (proto.NodeDeploymentReceipt, error)
	}); ok {
		receipt, err := staging.RedeployStatus(ctx, id)
		if err != nil {
			return "", err
		}
		raw, err := json.Marshal(receipt)
		return string(raw), err
	}
	if sameMachine {
		stager, ok := d.(interface {
			StageRedeploy(context.Context, string) error
		})
		if !ok {
			return "", fmt.Errorf("resident redeployment is unavailable")
		}
		if err := stager.StageRedeploy(ctx, id); err != nil {
			return "", err
		}
		return "staged_pending_idle", nil
	}
	if err := d.Redeploy(ctx, id); err != nil {
		return "", err
	}
	return fmt.Sprintf("Redeploy of %s (%s) was successful.", name, id), nil
}

// Target is the index of the machine selector names among the listed machines' ids and names: the one with that ID,
// else the one with that name. complete: the list holds every machine, so a selector that is no ID's may be a name.
func Target(selector string, ids, names []string, complete bool) (int, error) {
	selector = strings.TrimSpace(selector)
	if selector == "" {
		return 0, fmt.Errorf("machine is required")
	}
	if i := slices.Index(ids, selector); i >= 0 {
		return i, nil
	}
	if !complete {
		return 0, fmt.Errorf("machine list is incomplete; use a machine ID")
	}
	found := -1
	for i, name := range names {
		if name != selector {
			continue
		}
		if found >= 0 {
			return 0, fmt.Errorf("machine name %q is ambiguous; use its ID", selector)
		}
		found = i
	}
	if found < 0 {
		return 0, fmt.Errorf("no machine %q", selector)
	}
	return found, nil
}
