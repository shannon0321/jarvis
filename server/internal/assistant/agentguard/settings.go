package agentguard

import (
	"fmt"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/modelcatalog"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// CheckSendSettings validates model and effort values passed to agent_send for a session of agent that offers efforts.
func CheckSendSettings(agent string, efforts []string, model, effort string) error {
	if model != "" && !proto.ValidModelID(model) {
		return fmt.Errorf("invalid model %q; nothing was sent", model)
	}
	if !modelcatalog.Accepts(agent, efforts, effort) {
		if len(efforts) == 0 {
			e, _ := harnesspolicy.EngineOf(agent)
			efforts = e.EffortLevels()
		}
		return fmt.Errorf("invalid effort %q (choose %s); nothing was sent", effort, strings.Join(efforts, ", "))
	}
	return nil
}

// SettingsOnlyCheck verifies that a settings-only agent_send (empty text with model and/or effort) can update the
// target session in place without sending a message or starting a turn.
func SettingsOnlyCheck(label, machine string, c proto.Session, stopped, combined, recovering bool) error {
	if combined {
		return fmt.Errorf("changing model or effort with empty text cannot be combined with task, handoff, or attachments")
	}
	if stopped || c.Status == proto.StatusOffline {
		return fmt.Errorf("%s on %s is not running; send it text with the model or effort, and Persona resumes it with them", label, machine)
	}
	if c.Status == proto.StatusWorking || c.State == proto.StateWorking || !recovering && (c.Status == proto.StatusBlocked || c.State == proto.StateNeedsYou) {
		return fmt.Errorf("%s on %s is busy; wait until it is idle to change model or effort without text, or pass text to queue settings for its next turn", label, machine)
	}
	return nil
}

// FormatSettingsChange formats non-empty model and effort values for receipts and confirmation summaries.
func FormatSettingsChange(model, effort string) string {
	var parts []string
	if model != "" {
		parts = append(parts, "model="+model)
	}
	if effort != "" {
		parts = append(parts, "effort="+effort)
	}
	return strings.Join(parts, ", ")
}

// SettingsModeParams builds the session.modes RPC payload for an in-place model/effort update.
func SettingsModeParams(sessionID, model, effort string) map[string]any {
	p := map[string]any{"session_id": sessionID}
	if model != "" {
		p["model"] = model
	}
	if effort != "" {
		p["effort"] = effort
	}
	return p
}

// SettingsOnlyReceipt is the tool receipt returned after updating an idle Agent's settings in place.
func SettingsOnlyReceipt(label, machine, model, effort string) string {
	return fmt.Sprintf("Updated settings for %s on %s (%s). No message was sent and no turn was started.", label, machine, FormatSettingsChange(model, effort))
}
