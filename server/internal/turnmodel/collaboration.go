package turnmodel

import (
	"bytes"
	"cmp"
	"encoding/json"
	"strings"

	"mvdan.cc/sh/v3/syntax"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

var legacyAgentStart = lazyre.New(`^Started on .+?: session ([A-Za-z0-9_-]+),`)

type collaborationFields struct {
	Machine  string          `json:"machine_id"`
	Session  string          `json:"session_id"`
	Todo     string          `json:"todo_id"`
	InputID  string          `json:"input_id"`
	At       string          `json:"at"`
	Title    string          `json:"title"`
	Launcher string          `json:"launcher"`
	Prompt   string          `json:"prompt"`
	Text     string          `json:"text"`
	Note     string          `json:"note"`
	Delivery string          `json:"delivery"`
	Reason   string          `json:"reason"`
	Answers  json.RawMessage `json:"answers"`
	// TaskID, State and Error are an external Agent's (assistant/peera2a): its delegated task.
	TaskID string `json:"task_id"`
	State  string `json:"state"`
	Error  string `json:"error"`
}

func collaborationName(name string) string {
	if server, tool, ok := SplitMCP(name); ok {
		switch strings.TrimPrefix(server, "plugin_") {
		case "persona", "jarvis":
			name = tool
		default:
			return ""
		}
	} else {
		for _, server := range []string{"persona", "jarvis"} {
			for _, prefix := range []string{"mcp_" + server + "_", server + ":", server + "/", server + "."} {
				name = strings.TrimPrefix(name, prefix)
			}
		}
	}
	if strings.HasPrefix(name, "a2a_a2a_") {
		name = strings.TrimPrefix(name, "a2a_")
	}
	return name
}

func personaToolArgs(item *proto.Item) (string, json.RawMessage) {
	name := collaborationName(item.ToolName)
	raw := item.ToolInput
	if KindOf(NameOf(item.ToolName)) == proto.ToolKindExecute {
		name, raw = personaToolCommand(raw)
	}
	switch name {
	case "call_mcp_tool", "persona_call":
		var wrapper struct {
			ServerName string          `json:"ServerName"`
			Server     string          `json:"server_name"`
			ToolName   string          `json:"ToolName"`
			Tool       string          `json:"tool_name"`
			Name       string          `json:"name"`
			Arguments  json.RawMessage `json:"arguments"`
			Args       json.RawMessage `json:"args"`
			Describe   bool            `json:"describe"`
		}
		if json.Unmarshal(raw, &wrapper) != nil || wrapper.Describe {
			return "", nil
		}
		if name == "call_mcp_tool" && cmp.Or(wrapper.ServerName, wrapper.Server) != "persona" {
			return "", nil
		}
		name = collaborationName(cmp.Or(wrapper.ToolName, wrapper.Tool, wrapper.Name))
		raw = wrapper.Arguments
		if len(raw) == 0 {
			raw = wrapper.Args
		}
	}
	var encoded string
	if len(raw) > 0 && raw[0] == '"' && json.Unmarshal(raw, &encoded) == nil {
		raw = json.RawMessage(encoded)
	}
	return name, raw
}

// HasWorkProcessCard keeps process receipts available for the collapsed chat summary, and a review or a question passed
// on, which is the mark of its turn's line.
func HasWorkProcessCard(item *proto.Item) bool {
	name, raw := personaToolArgs(item)
	switch name {
	case "task_plan", "task_review", "decision_request", "ask_escalate", "report_to_supervisor", "schedule_followup", "schedule_cancel",
		"phone_reminders_create", "phone_calendar_create_event":
		return true
	default:
		return collaborationCall(name, raw) != nil
	}
}

// CollaborationCall projects the Persona action independently of the CLI that recorded it.
func CollaborationCall(item *proto.Item) *proto.CollaborationFacet {
	name, raw := personaToolArgs(item)
	return collaborationCall(name, raw)
}

// IsAgentSendCall classifies a displayed action, including saved command calls.
func IsAgentSendCall(item *proto.Item) bool {
	name, _ := personaToolArgs(item)
	return name == "agent_send"
}

func collaborationCall(name string, raw json.RawMessage) *proto.CollaborationFacet {
	kind, status := "", ""
	switch name {
	case "a2a_create", "agent_create", "agent_start":
		kind, status = "create", "starting"
	case "a2a_send", "agent_send", "interaction_answer":
		kind, status = "send", "sending"
	default:
		return nil
	}
	var args collaborationFields
	if json.Unmarshal(raw, &args) != nil {
		return nil
	}
	body := args.Text
	if kind == "create" {
		body = cmp.Or(args.Prompt, args.Text)
	} else {
		if name == "interaction_answer" && len(args.Answers) > 0 && string(args.Answers) != "null" {
			body = string(args.Answers)
		}
		if name == "agent_send" {
			if strings.TrimSpace(body) == "" || args.Session == "" && args.Todo == "" {
				return nil
			}
		} else if args.Session == "" {
			return nil
		}
	}
	return &proto.CollaborationFacet{Kind: kind, Status: status, TargetMachine: args.Machine,
		TargetSessionID: args.Session, Title: args.Title, Launcher: args.Launcher, Text: textfmt.Clip(strings.TrimSpace(body), 500)}
}

// WorkCollaborationResult projects the typed outcome of a native work tool.
func WorkCollaborationResult(call proto.CollaborationFacet, item *proto.Item) *proto.CollaborationFacet {
	if collaborationDidNotComplete(&call, item) {
		return &call
	}
	if receipt := workReceipt(item.WorkReceipt, "agent_send"); call.Kind == "send" && item.ToolUseID != "" && receipt != nil {
		call.TargetMachine, call.TargetSessionID = receipt.MachineID, receipt.SessionID
		call.Title = cmp.Or(receipt.SessionTitle, call.Title)
		call.Status, call.Reason, call.InputID = receipt.Delivery, receipt.Reason, receipt.InputID
		if call.Status == "failed" {
			call.InputID, call.Error = "", textfmt.Clip(textfmt.OneLine(receipt.Reason), 240)
		}
	}
	return &call
}

// HistoricalWorkCollaborationResult reads the original agent_send receipt
// marker on saved rows. Some exports retain only the tool's display text.
func HistoricalWorkCollaborationResult(call proto.CollaborationFacet, item *proto.Item) *proto.CollaborationFacet {
	if item.WorkReceipt != nil {
		return WorkCollaborationResult(call, item)
	}
	if collaborationDidNotComplete(&call, item) {
		return &call
	}
	_, raw, ok := strings.Cut(item.Text, "\nPersona delivery: ")
	var receipt collaborationFields
	if !ok || json.Unmarshal([]byte(raw), &receipt) != nil || receipt.Machine == "" || receipt.Session == "" ||
		receipt.Delivery == "" && receipt.InputID == "" && !strings.HasPrefix(receipt.At, "input:") {
		return &call
	}
	switch receipt.Delivery {
	case "", "delivering", "waiting", "delivered", "failed", proto.InputAccepted, proto.InputHeld, proto.InputExpired, proto.InputUnconfirmed, proto.InputVisible:
		return projectHistoricalCollaboration(call, item, receipt)
	default:
		return &call
	}
}

func collaborationDidNotComplete(call *proto.CollaborationFacet, item *proto.Item) bool {
	switch ToolStatusOfResult(item) {
	case proto.ToolStatusFailed, proto.ToolStatusDenied, proto.ToolStatusInterrupted:
		call.Status, call.Error = "failed", textfmt.Clip(textfmt.OneLine(item.Text), 240)
		return true
	case proto.ToolStatusBackground:
		return true
	}
	return false
}

// CollaborationResult reads an older collaboration receipt from saved history.
func CollaborationResult(call proto.CollaborationFacet, item *proto.Item) *proto.CollaborationFacet {
	if item.WorkReceipt != nil {
		return WorkCollaborationResult(call, item)
	}
	if collaborationDidNotComplete(&call, item) {
		return &call
	}
	return projectHistoricalCollaboration(call, item, collaborationReceipt(item.Text))
}

func projectHistoricalCollaboration(call proto.CollaborationFacet, item *proto.Item, receipt collaborationFields) *proto.CollaborationFacet {
	call.TargetMachine = cmp.Or(receipt.Machine, call.TargetMachine)
	call.TargetSessionID = cmp.Or(receipt.Session, call.TargetSessionID)
	call.Title = cmp.Or(receipt.Title, call.Title)
	call.Launcher = cmp.Or(receipt.Launcher, call.Launcher)
	call.InputID = receipt.InputID
	if call.InputID == "" {
		if id, ok := strings.CutPrefix(receipt.At, "input:"); ok {
			call.InputID = id
		}
	}
	if call.Kind == "create" {
		if call.TargetSessionID == "" {
			if match := legacyAgentStart.FindStringSubmatch(strings.TrimSpace(item.Text)); match != nil {
				call.TargetSessionID = match[1]
			}
		}
		if call.TargetSessionID != "" {
			call.Status = "started"
		} else if strings.Contains(item.Text, "no agent was started") || strings.Contains(item.Text, "nothing was started") {
			call.Status, call.Error = "failed", textfmt.Clip(textfmt.OneLine(item.Text), 240)
		}
		return &call
	}
	switch receipt.Delivery {
	case "delivering", "waiting", "delivered", "failed", proto.InputAccepted, proto.InputHeld, proto.InputExpired, proto.InputUnconfirmed, proto.InputVisible:
		call.Status, call.Reason = receipt.Delivery, receipt.Reason
	default:
		switch text := strings.TrimSpace(item.Text); {
		case receipt.TaskID != "" && receipt.State != "": // an external Agent's answer from before it said delivery
			call.Status = PeerDelivery(receipt.State, strings.HasPrefix(receipt.Note, "Withdrawn."))
		case strings.HasPrefix(text, "The user declined"), strings.Contains(text, "nothing was sent"), strings.HasPrefix(text, "not sent:"):
			call.Status = "failed"
		case strings.HasPrefix(text, "Queued for "):
			call.Status = "waiting"
		case externalAgent(call.TargetSessionID): // what nothing says arrived is not said to have arrived
			call.Status = proto.InputUnconfirmed
		default: // a send inside Persona went: its results say so in many ways, and its refusals are errors
			call.Status = "delivered"
		}
	}
	if call.Status == "failed" {
		call.InputID = ""
		call.Error = textfmt.Clip(textfmt.OneLine(cmp.Or(receipt.Note, receipt.Error, item.Text)), 240)
	}
	return &call
}

// externalAgent reports whether session addresses an external Agent or a task delegated to one: a2a_send's peer:<id> and
// xa2a_ ids (assistantwire.PeerAddressPrefix and PeerTaskPrefix, which this package does not import).
func externalAgent(session string) bool {
	return strings.HasPrefix(session, "peer:") || strings.HasPrefix(session, "xa2a_")
}

// PeerDelivery is what became of a message to an external Agent, in the words of a send's delivery, by the state of
// its delegated task (assistant/peera2a): one still pending waits; one the peer took, answers or finished was
// delivered; one that failed, was refused before it left or was withdrawn earlier was not. withdrew: the send asked
// for the withdrawal, which went through.
func PeerDelivery(state string, withdrew bool) string {
	switch state {
	case "pending":
		return "waiting"
	case "accepted", "needs_input", "completed":
		return "delivered"
	case "failed", "blocked_dlp":
		return "failed"
	case "cancelled":
		if withdrew {
			return "delivered"
		}
		return "failed"
	}
	return proto.InputUnconfirmed
}

// Results may be the MCP JSON body or a human-readable receipt followed by its JSON address.
func collaborationReceipt(text string) collaborationFields {
	if _, receipt, ok := strings.Cut(text, "\nPersona delivery: "); ok {
		text = receipt
	}
	type content struct {
		Text string `json:"text"`
	}
	var blocks []content
	if strings.HasPrefix(strings.TrimSpace(text), "[") && json.Unmarshal([]byte(text), &blocks) == nil {
		for _, block := range blocks {
			if receipt, ok := scanCollaborationReceipt(block.Text); ok {
				return receipt
			}
		}
		return collaborationFields{}
	}
	var wrapped struct {
		Content    []content       `json:"content"`
		Structured json.RawMessage `json:"structuredContent"`
	}
	if json.Unmarshal([]byte(text), &wrapped) == nil {
		if receipt, ok := scanCollaborationReceipt(string(wrapped.Structured)); ok {
			return receipt
		}
		for _, block := range wrapped.Content {
			if receipt, ok := scanCollaborationReceipt(block.Text); ok {
				return receipt
			}
		}
	}
	receipt, _ := scanCollaborationReceipt(text)
	return receipt
}

func scanCollaborationReceipt(text string) (collaborationFields, bool) {
	for i := strings.IndexByte(text, '{'); i >= 0; i = strings.IndexByte(text, '{') {
		var receipt collaborationFields
		if json.NewDecoder(strings.NewReader(text[i:])).Decode(&receipt) == nil &&
			(receipt.Session != "" || receipt.Machine != "" || receipt.Delivery != "") {
			return receipt, true
		}
		text = text[i+1:]
	}
	return collaborationFields{}, false
}

// Inspect literal command arguments only. Shell expansions cannot establish what a tool was given.
func personaToolCommand(raw json.RawMessage) (string, json.RawMessage) {
	if !bytes.Contains(raw, []byte("personad")) && !bytes.Contains(raw, []byte("persona-node")) {
		return "", nil
	}
	var input struct {
		Command string `json:"command"`
		Cmd     string `json:"cmd"`
	}
	if json.Unmarshal(raw, &input) != nil {
		return "", nil
	}
	command := cmp.Or(input.Command, input.Cmd)
	file, err := syntax.NewParser().Parse(strings.NewReader(command), "")
	if err != nil {
		return "", nil
	}
	var name string
	var args json.RawMessage
	syntax.Walk(file, func(node syntax.Node) bool {
		if name != "" {
			return false
		}
		stmt, ok := node.(*syntax.Stmt)
		if !ok {
			return true
		}
		call, ok := stmt.Cmd.(*syntax.CallExpr)
		if !ok || len(call.Args) < 3 || literalWord(call.Args[1]) != "tool" {
			return true
		}
		program := literalWord(call.Args[0])
		program = program[strings.LastIndexByte(program, '/')+1:]
		if program != "personad" && program != "persona-node" {
			return true
		}
		switch tool := literalWord(call.Args[2]); tool {
		case "a2a_create", "a2a_send", "agent_create", "agent_start", "agent_send", "interaction_answer",
			"task_plan", "task_review", "decision_request", "ask_escalate", "report_to_supervisor",
			"schedule_followup", "schedule_cancel", "phone_reminders_create", "phone_calendar_create_event":
			for _, word := range call.Args[3:] {
				if value := literalWord(word); strings.HasPrefix(value, "{") && json.Valid([]byte(value)) {
					name, args = tool, json.RawMessage(value)
					return false
				}
			}
			for _, redir := range stmt.Redirs {
				if redir.Hdoc != nil {
					if value := literalWord(redir.Hdoc); json.Valid([]byte(value)) {
						name, args = tool, json.RawMessage(value)
						return false
					}
				}
			}
		}
		return true
	})
	return name, args
}

func literalWord(word *syntax.Word) string {
	out := strings.Builder{}
	for _, part := range word.Parts {
		switch value := part.(type) {
		case *syntax.Lit:
			out.WriteString(value.Value)
		case *syntax.SglQuoted:
			if value.Dollar {
				return ""
			}
			out.WriteString(value.Value)
		case *syntax.DblQuoted:
			if len(value.Parts) != 1 {
				return ""
			}
			single, ok := value.Parts[0].(*syntax.Lit)
			if !ok {
				return ""
			}
			out.WriteString(strings.NewReplacer(`\\`, `\`, `\"`, `"`, `\$`, `$`).Replace(single.Value))
		default:
			return ""
		}
	}
	return out.String()
}
