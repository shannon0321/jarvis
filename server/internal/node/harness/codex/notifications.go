package codex

// MethodSafetyBufferingUpdated reports a change in the model's output buffering.
const MethodSafetyBufferingUpdated = "model/safetyBuffering/updated"

// isUnprojectedNotification matches app-server notifications with no Persona
// projection. Some describe facilities owned by a different app-server client
// and can arrive before, or outside of, a thread binding.
func isUnprojectedNotification(method string) bool {
	switch method {
	// Account, setup, and discovery updates are separate from a conversation.
	case "account/addCreditsNudgeEmail/completed", "account/gatewayOAuth/changed",
		"account/login/completed", "account/rateLimits/updated", "account/updated",
		"app/list/updated", "externalAgentConfig/import/completed", "externalAgentConfig/import/progress",
		"mcpServer/event/stream/notification", "mcpServer/oauthLogin/completed", "mcpServer/startupStatus/updated",
		"project/changed", "remoteControl/status/changed", "skills/changed",
		"windows/worldWritableWarning", "windowsSandbox/setupCompleted":
		return true
	// These streams belong to explicit command, filesystem, search, or realtime clients.
	case "command/exec/outputDelta", "process/outputDelta", "fs/changed",
		"fuzzyFileSearch/sessionCompleted", "fuzzyFileSearch/sessionUpdated", "thread/search/partial",
		"thread/realtime/closed", "thread/realtime/error", "thread/realtime/item/completed",
		"thread/realtime/item/started", "thread/realtime/item/transcript/delta", "thread/realtime/itemAdded",
		"thread/realtime/outputAudio/delta", "thread/realtime/sdp", "thread/realtime/started",
		"thread/realtime/transcript/delta", "thread/realtime/transcript/done",
		"turn/btw/completed", "turn/btw/delta", "turn/btw/failed":
		return true
	// The CLI owns these decisions. Persona uses server requests for approval
	// and thread/settings/updated for the selected model configuration.
	case "autoApprovalReview/strictReviewRequired", "item/autoApprovalReview/completed", "item/autoApprovalReview/started",
		"mode/changeRequested", "mode/changeResolved", "model/fallback", "model/loopDetectedRecovering",
		"model/rerouted", "model/verification", "modelProvider/authRecoveryCompleted", "modelProvider/authRecoveryStarted":
		return true
	// The transcript projects completed items and authoritative thread changes.
	case "hook/started", "hook/completed", "item/fileChange/patchUpdated", "item/mcpToolCall/progress",
		"item/reasoning/summaryPartAdded", "memory/dream/completed", "memory/dream/failed",
		"rawResponse/completed", "recap/failed", "recap/generated", "queue/status",
		"thread/attachment/updated", "thread/environment/connected", "thread/environment/disconnected",
		"thread/inboxStatus/updated", "thread/name/generated", "thread/prediction/updated", "thread/project/updated",
		"thread/promptSuggestion", "thread/queue/changed", "thread/readState/changed", "thread/section/changed",
		"thread/worktreeSession/entered", "thread/worktreeSession/exited", "thread/worktreeSession/updated",
		"turn/diff/updated", "turn/moderationMetadata", "workflow/updated", "workflowDefinition/updated":
		return true
	default:
		return false
	}
}
