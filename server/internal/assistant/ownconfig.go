package assistant

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/aiwire"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/managerconf"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// ownConfig is what the manager's manager.json says that the hub's hello used to (AGENTS/operations/config.md "manager.json"):
// whose assistant it is, where it runs by default, the Agents business's limits, the models and how
// long a card waits. A section manager.json has replaces the hello's; one it has not keeps it (an older hub still
// sends them).
type ownConfig struct {
	Assistant *struct {
		Owner                         *string `json:"owner"`
		Notes                         *string `json:"notes"`
		Machine                       *string `json:"machine"`
		Launcher                      *string `json:"launcher"`
		CompleteAgentlessTodos        bool    `json:"complete_agentless_todos"`
		SupervisionBatchMinutes       *int    `json:"supervision_batch_minutes"`
		TaskExecutionWaitSeconds      *int    `json:"task_execution_wait_seconds"`
		TaskExecutionLegacyFallback   *bool   `json:"task_execution_legacy_fallback"`
		NodeUpdateHandoffGraceSeconds *int    `json:"node_update_handoff_grace_seconds"`
	} `json:"assistant"`
	Agents *assistantwire.AgentsConfig `json:"agents"`
	AI     *aiwire.Config              `json:"ai"`
	// Inbox model baselines overlay the hello when supplied.
	Inbox *struct {
		TriageAI *aiwire.Config `json:"triage_ai"`
		JudgeAI  *aiwire.Config `json:"judge_ai"`
	} `json:"inbox"`
	HookTimeoutMinutes *int `json:"hook_timeout_minutes"`
}

// readOwnConfig reads file's sections; a missing file is none (the hello's stand). One that does not read is an
// error: the manager does not start with it (moveConfig), and one running keeps what it last read (setHello).
func readOwnConfig(file string) (ownConfig, error) {
	var c ownConfig
	if file == "" {
		return c, nil
	}
	b, err := managerconf.Sections(file)
	if err != nil {
		if os.IsNotExist(err) {
			return c, nil
		}
		return c, err
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return c, err
	}
	if a := c.Assistant; a != nil {
		if a.SupervisionBatchMinutes != nil {
			if minutes := *a.SupervisionBatchMinutes; minutes < 0 || minutes > maxSupervisionBatchMinutes {
				return c, fmt.Errorf("assistant.supervision_batch_minutes must be between 0 and %d", maxSupervisionBatchMinutes)
			}
		}
		if a.TaskExecutionWaitSeconds != nil && (*a.TaskExecutionWaitSeconds < 0 || *a.TaskExecutionWaitSeconds > 3600) {
			return c, fmt.Errorf("assistant.task_execution_wait_seconds must be between 0 and 3600")
		}
		if a.NodeUpdateHandoffGraceSeconds != nil && (*a.NodeUpdateHandoffGraceSeconds < 0 || *a.NodeUpdateHandoffGraceSeconds > proto.MaxNodeUpdateHandoffGraceSeconds) {
			return c, fmt.Errorf("assistant.node_update_handoff_grace_seconds must be between 0 and %d", proto.MaxNodeUpdateHandoffGraceSeconds)
		}
	}
	return c, nil
}

// validatePlacement rejects a configured assistant machine that the hub classifies as work.
func (c ownConfig) validatePlacement(h Hello) error {
	if a := c.Assistant; a != nil && a.Machine != nil && slices.Contains(h.Assistant.WorkMachines, *a.Machine) {
		return i18n.Err("machine-trust.assistant_machine", i18n.Args{"machine": *a.Machine})
	}
	return nil
}

// over is h with c's sections in place of the hello's.
func (c ownConfig) over(h Hello) Hello {
	if a := c.Assistant; a != nil {
		h.Assistant.CompleteAgentlessTodos = a.CompleteAgentlessTodos
		if a.SupervisionBatchMinutes != nil {
			h.Assistant.SupervisionBatchMinutes = a.SupervisionBatchMinutes
		}
		if a.TaskExecutionWaitSeconds != nil {
			h.Assistant.TaskExecutionWaitSeconds = a.TaskExecutionWaitSeconds
		}
		if a.TaskExecutionLegacyFallback != nil {
			h.Assistant.TaskExecutionLegacyFallback = a.TaskExecutionLegacyFallback
		}
		if a.NodeUpdateHandoffGraceSeconds != nil {
			h.Assistant.NodeUpdateHandoffGraceSeconds = a.NodeUpdateHandoffGraceSeconds
		}
		if a.Owner != nil {
			h.Owner = strings.TrimSpace(*a.Owner)
		}
		if a.Notes != nil {
			h.OwnerNotes = strings.TrimSpace(*a.Notes)
		}
		if a.Machine != nil && slices.Contains(h.Assistant.Machines, *a.Machine) && !slices.Contains(h.Assistant.WorkMachines, *a.Machine) {
			h.Assistant.MachineID = *a.Machine
		}
		if a.Launcher != nil {
			h.Assistant.Launcher = *a.Launcher
		}
	}
	if c.Agents != nil {
		h.Agents = *c.Agents
	}
	if c.AI != nil {
		h.Models.AI = *c.AI
	}
	if in := c.Inbox; in != nil {
		if in.TriageAI != nil {
			h.Models.TriageAI = in.TriageAI
		}
		if in.JudgeAI != nil {
			h.Models.JudgeAI = in.JudgeAI
		}
	}
	if m := c.HookTimeoutMinutes; m != nil {
		minutes := *m
		if minutes <= 0 { // as hub.json's always was: 0 or below is the default
			minutes = 30
		}
		h.Notify.HookTimeoutMS = (time.Duration(minutes) * time.Minute).Milliseconds()
	}
	if slices.Contains(h.Assistant.WorkMachines, h.Assistant.MachineID) {
		h.Assistant.MachineID = ""
	}
	return h
}

// ValidateOwnConfig checks the assistant's sections before the manager starts.
func ValidateOwnConfig(file string) error {
	_, err := readOwnConfig(file)
	return err
}
