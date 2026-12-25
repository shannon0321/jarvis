package agentguard

import (
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/harnesswire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// RelayBusyCodes are refusals from a conversation that cannot accept a relay now and will later: the codes the adapter
// contract holds or retries (harnesswire.SendRefusalOf).
var RelayBusyCodes = harnesswire.WaitingRefusals()

// RelayAdapterSetupCodes are external launcher refusals that require the owner to fix connection setup.
var RelayAdapterSetupCodes = []string{
	"adapter_disabled", "adapter_credentials_missing", "adapter_config_conflict",
	"adapter_scope_required", "adapter_sandbox_unsupported", "adapter_probe_unsupported", "adapter_protocol_unsupported",
	"adapter_runtime_unsupported", "adapter_purpose_unsupported", "adapter_platform_unsupported", "adapter_target_not_found",
	"adapter_model_not_found", "adapter_inventory_invalid",
}

// RelaySetupCodes are refusals the owner resolves by fixing setup, after which the message can be delivered.
var RelaySetupCodes = append([]string{
	proto.CodeClaudeMissing, proto.CodeLauncherMissing, assistantwire.CodeNoDevice,
	proto.CodeNodeOutdated, proto.CodeLauncherOutOfScope, proto.CodeLauncherOwnService, assistantwire.CodeLauncherOtherKind,
	"assistant_launcher_profile_switch",
}, RelayAdapterSetupCodes...)

// SendParams builds session.send parameters with optional notice dismissal and client_msg_id.
func SendParams(session, text, id string, dismissNotice bool) map[string]any {
	p := map[string]any{"session_id": session, "text": text}
	if dismissNotice {
		p["dismiss_notice"] = true
	}
	if id != "" {
		p["client_msg_id"] = id
	}
	return p
}
