package prompts

// PersonaCall is the wire name of the MCP server's progressive catalog tool.
const PersonaCall = "persona_call"

// ToolInfo is the wire name of the read-only two-level tool documentation tool.
const ToolInfo = "tool_info"

// RenderJSONOnly is a system prompt with the line asking for a bare JSON object after it (tools/json_only).
func RenderJSONOnly(system string) string { return render("tools/json_only", system) }

// LauncherRunTurn is one turn of a conversation an API purpose sends to a launcher's CLI (tools/launcher_run_input).
type LauncherRunTurn struct {
	Assistant bool // the model's own earlier answer; else the user's
	Text      string
}

// RenderLauncherRunInput is a conversation of several turns as one prompt, for a CLI run that takes a single message
// (assistant/models_run.go).
func RenderLauncherRunInput(turns []LauncherRunTurn) string {
	return render("tools/launcher_run_input", turns)
}

// RenderLauncherCheck is the one-word prompt Settings › Models' "Test" runs a launcher with (tools/launcher_check).
func RenderLauncherCheck() string { return render("tools/launcher_check", nil) }

// JSONSchema is an extension's system prompt (may be empty) and the JSON Schema its reply must match, indented
// (tools/json_schema, model.complete's json_schema; assistant/model_rpc.go).
type JSONSchema struct{ System, Schema string }

func RenderJSONSchema(in JSONSchema) string { return render("tools/json_schema", in) }

// RenderJSONSchemaRetry is the turn asking once more after a reply that did not match the schema: problem says
// what was wrong (tools/json_schema_retry).
func RenderJSONSchemaRetry(problem string) string { return render("tools/json_schema_retry", problem) }

// MCPInstructions is what `personad mcp` says of its tools when a client connects (tools/mcp_instructions, the
// initialize answer's instructions, mcpserver): Assistant is an assistant conversation's process, which has the
// assistant's tools too. It is written before any tool is listed and read by every runtime (Claude Code puts it in the
// system prompt, Antigravity stores it beside the tools), so it names no Lark tool, which only some installs have, and
// no runtime's own way of asking the user.
type MCPInstructions struct {
	Assistant      bool
	Guest          bool
	Agy            bool
	InteractiveTTY bool
}

func RenderMCPInstructions(in MCPInstructions) string {
	text := render("tools/mcp_instructions", in)
	if in.InteractiveTTY {
		text += "\n\n" + RenderInteractiveTTY()
	}
	return text
}

// RenderLoadAllToolsSetting describes tool loading to persona_settings callers.
func RenderLoadAllToolsSetting() string { return render("tools/load_all_tools_setting", nil) }

// RenderLoadAllToolsSaved returns the setBoolSetting format for the saved value.
func RenderLoadAllToolsSaved() string { return render("tools/load_all_tools_saved", nil) }

type AgyCompactTool struct {
	Name        string
	Description string
}

func RenderAgyCompactTool(in AgyCompactTool) string { return render("tools/agy_compact_tool", in) }

// AgyDeferred is persona_call's description on Antigravity with the tools deferred behind it for lack of room.
type AgyDeferred struct {
	Description string
	Names       []string
}

func RenderAgyDeferred(in AgyDeferred) string { return render("tools/agy_deferred", in) }

// RenderCatalogSources goes with a persona_call listing too long for one page, which names each source instead.
func RenderCatalogSources() string { return render("tools/catalog_sources", nil) }

// PlanReceipt records dispatch separately from verified startup.
type PlanReceipt struct {
	Tasks         []PlanReceiptTask
	MainOpen      *int // Main only, current direct assignments including pending handoffs
	Plan, Parents string
	RulesUnread   bool // the owner's rules could not be read, so none went along
}

// PlanReceiptTask is one queued task: its start error, or its to-do and the queue it waits in, with its phase, whether
// it is read-only, and the limits its launcher or node does not hold by capability.
type PlanReceiptTask struct {
	Title, Machine, TodoID, Error, Parent string
	Group                                 string
	Away                                  string // the computer of the Agent named for it, while that is away
	WaitingOn                             []string
	Catalog                               []string
	PreviousLaunchUnconfirmed             bool
	Supervisor                            string // current owner: self, main, agent or a conversation ID
	Pending                               bool   // the request's supervisor is pending
	Agent                                 string // the Agent named for it, which joins others there or is resumed for it
	Joins, Resumed                        bool
	Follows                               string // the earlier to-do a new Agent's brief points to
}

// Shared reports a group once. Mixed assignments stay beside their tasks.
func (in PlanReceipt) Shared() string {
	if len(in.Tasks) < 2 || in.Tasks[0].Group == "" {
		return ""
	}
	first := in.Tasks[0]
	for _, t := range in.Tasks {
		if t.Error != "" || t.Group != first.Group || t.Supervisor != first.Supervisor || t.Pending != first.Pending {
			return ""
		}
	}
	if first.Pending {
		return "pending"
	}
	return first.Supervisor
}

// RenderPlanReceipt is task_plan's answer once its plan is queued.
func RenderPlanReceipt(in PlanReceipt) string { return render("tools/plan_receipt", in) }

// SupervisorChoice is todo_update's answer to supervisor for to-do ID. Agent says how far the supervisor Agent chosen for
// it is (seated, starting, or waiting for an Agent at work), "" when this conversation supervises. Count is how many of
// its open to-dos the Agent has or gets, Kept those that stay here, and Mine those this conversation took over.
type SupervisorChoice struct {
	ID, Agent string
	Count     int
	Kept      []string
	Mine      []SupervisedTodo
}

// RenderSupervisorChoice is what todo_update answers to supervisor (tools/supervisor_choice).
func RenderSupervisorChoice(c SupervisorChoice) string { return render("tools/supervisor_choice", c) }

func RenderTaskParentReceipt(id, title string) string {
	return render("tools/task_parent_receipt", struct{ ID, Title string }{id, title})
}

type TaskLinks struct {
	ParentID, ParentTitle, NextActor, Phase string
	Steps                                   TaskProgress
	WaitingOn, Unblocks                     []TaskLink
}

type TaskProgress struct {
	Done, Total, Running, Queued int
}

type TaskLink struct {
	ID, Title, Parent string
	Ended             bool
}

func RenderTaskLinks(in TaskLinks) string { return render("tools/task_links", in) }
