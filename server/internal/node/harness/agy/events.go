package agy

import (
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// UnhandledEvent reports a native schema gap without carrying the payload.
type UnhandledEvent struct {
	SessionID string
	Event     string
	StepType  string
	Reason    string
	Flags     byte
}

func (e UnhandledEvent) Notice(at time.Time) proto.Item {
	kind := e.StepType
	if kind == "" {
		kind = e.Event
	}
	severity := proto.NoticeSeverityInfo
	if e.Event == "elicitation/create" || e.Event == "session/request_permission" {
		severity = proto.NoticeSeverityWarning
	}
	return proto.Item{TS: at, Role: "system", Kind: proto.KindNotice, Facets: &proto.ItemFacets{
		Native: &proto.NativeRef{Agent: "agy", Type: kind},
		Notice: &proto.NoticeFacet{Code: proto.NoticeCodeUnknownEvent, Severity: severity,
			Args: map[string]string{"type": kind, "reason": e.Reason}},
	}}
}

// StepType normalizes the protobuf and native export spellings.
func StepType(kind string) string { return strings.TrimPrefix(kind, "CORTEX_STEP_TYPE_") }

// KnownStepType covers the Antigravity CLI CortexStepType descriptor and the
// Persona overlay types. The specialized tool variants share a result shape.
func KnownStepType(kind string) bool {
	switch StepType(kind) {
	case "UNSPECIFIED", "USER_INPUT", "CHECKPOINT", "PLANNER_RESPONSE", "GENERIC", "SYSTEM_MESSAGE",
		"PERSONA_MODE_SWITCH", "ERROR_MESSAGE", "PERSONA_ERROR", "AGENCY_TOOL_CALL", "ASK_QUESTION",
		"BLAZE_BUILD_TARGETS", "BLAZE_TEST_TARGETS", "BRAIN_UPDATE", "BROWSER_CLICK_ELEMENT",
		"BROWSER_DRAG_PIXEL_TO_PIXEL", "BROWSER_GET_DOM", "BROWSER_GET_NETWORK_REQUEST", "BROWSER_INPUT",
		"BROWSER_LIST_NETWORK_REQUESTS", "BROWSER_MOUSE_DOWN", "BROWSER_MOUSE_UP", "BROWSER_MOUSE_WHEEL",
		"BROWSER_MOVE_MOUSE", "BROWSER_PRESS_KEY", "BROWSER_REFRESH_PAGE", "BROWSER_RESIZE_WINDOW",
		"BROWSER_SCROLL", "BROWSER_SCROLL_DOWN", "BROWSER_SCROLL_UP", "BROWSER_SELECT_OPTION", "BROWSER_SUBAGENT",
		"BUILD_CLEANER", "CAPTURE_BROWSER_CONSOLE_LOGS", "CAPTURE_BROWSER_SCREENSHOT", "CIDER_AGENT_DUMMY",
		"CLICK_BROWSER_PIXEL", "CLIPBOARD", "CLOUD_SQL_EXECUTE_SQL", "CLOUD_SQL_UPDATE_SCHEMA",
		"CODE_ACKNOWLEDGEMENT", "CODE_ACTION", "CODE_SEARCH", "COMMAND_STATUS", "COMPILE", "COMPILE_APPLET",
		"CONVERSATION_HISTORY", "CRITIQUE", "DELETE_DIRECTORY", "DEPLOY_FIREBASE", "DIRECTORY_RULES", "DUMMY",
		"EDIT_NOTEBOOK", "EPHEMERAL_MESSAGE", "EXECUTE_BROWSER_JAVASCRIPT", "EXECUTE_NOTEBOOK", "FILE_CHANGE",
		"FIND", "FINDINGS", "FIND_ALL_REFERENCES", "FINISH", "GENERATE_IMAGE", "GIT_COMMIT", "GREP_SEARCH",
		"INSTALL_APPLET_DEPENDENCIES", "INSTALL_APPLET_PACKAGE", "INTERNAL_SEARCH", "INVOKE_SUBAGENT",
		"KI_INSERTION", "KNOWLEDGE_ARTIFACTS", "KNOWLEDGE_GENERATION", "LINT_APPLET", "LINT_DIFF",
		"LIST_BROWSER_PAGES", "LIST_DIRECTORY", "LIST_RESOURCES", "MANAGER_FEEDBACK", "MCP_TOOL", "MEMORY",
		"MOMA", "MOVE", "MQUERY", "NOTIFY_USER", "OPEN_BROWSER_URL", "PLAN_INPUT", "POST_PR_REVIEW",
		"PROPOSAL_FEEDBACK", "PROPOSE_AI_COMMENTS", "PROPOSE_CODE", "READ_BROWSER_PAGE", "READ_NOTEBOOK",
		"READ_RESOURCE", "READ_TERMINAL", "READ_URL_CONTENT", "RESTART_DEV_SERVER", "RETRIEVE_CONTENT",
		"RETRIEVE_MEMORY", "RPC_ACTION", "RUN_COMMAND", "RUN_EXTENSION_CODE", "SEARCH_WEB", "SEND_COMMAND_INPUT",
		"SET_UP_CLOUD_SQL", "SET_UP_FIREBASE", "SHELL_EXEC", "START_CODE_REVIEW", "SUGGESTED_RESPONSES",
		"TASK_BOUNDARY", "TOOL_CALL_CHOICE", "TOOL_CALL_PROPOSAL", "TOOL_SEARCH", "TRAJECTORY_CHOICE",
		"TRAJECTORY_SEARCH", "VIEW_CODE_ITEM", "VIEW_CONTENT_CHUNK", "VIEW_FILE", "VIEW_FILE_OUTLINE",
		"WAIT", "WORKSPACE_API", "WRITE_BLOB":
		return true
	default:
		return false
	}
}
