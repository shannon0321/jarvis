package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/turnctx"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// These ceilings track what conversations carry in every request. Keep the static prompts and schemas lean.
const (
	bareStandingRulesBytesBudget         = 1_711
	standingRulesWithGuidanceBytesBudget = 2_217
	// assistantToolsBudget caps the assistant conversation's total builtin tool list (toolNames). The owner asked for
	// schedule_update, which edits a routine or follow-up in place; it loads through persona_call, not up front.
	assistantToolsBudget = 21
	// coreToolsBudget caps the assistant conversation's static core tool list (coreTools). It includes the planning
	// tools (task_plan, todo_list, todo_create, list_followups) a main conversation needs after every compaction, and
	// the owner-requested Main-only decision and settings tools (toolpriority.MainOnly).
	coreToolsBudget = 16
	// agentToolsBudget: the Agents' own tools an Agent always lists (AgentTools).
	agentToolsBudget = 1
	// coreToolBytesBudget: the static core tools declared up front, in wire bytes ({name, description, input_schema}
	// as JSON), the extensions' and the Lark tools aside.
	coreToolBytesBudget = 22_200
	// mainEagerWireBytesBudget: a main conversation's actual eager wire tools plus persona_call (its own larger
	// persona_settings schema included).
	mainEagerWireBytesBudget = 24_800
	// Role text in the first-message context block, in bytes.
	workerRoleBytesBudget     = 221
	supervisorRoleBytesBudget = 480
	// The Supervisor Agent's eager review tools and full wire declaration (including persona_call).
	leaderToolsBudget          = 7
	leaderToolBytesBudget      = 6_450
	leaderEagerWireBytesBudget = 7_500
	// workerToolBytesBudget: a standalone worker Agent's actual eager wire tools plus persona_call
	// (ConditionTools and A2AToolNames stay behind persona_call).
	workerEagerToolsBudget = 1
	workerToolBytesBudget  = 3_100
	// mainSettingsToolBytesBudget: Main's persona_settings declaration in wire bytes; its launcher and connection
	// details and every key's schema are behind describe (progressive disclosure), so it must not grow back.
	mainSettingsToolBytesBudget = 3_645
	// mainBoardBytesBudget: Main's whole board of open work, the most a message to the main conversation carries of it
	// (on its first turn, after a compaction and every turnctx.BoardEvery turns; otherwise its changes or nothing),
	// with 40 open to-dos. It replaces the [Tasks Watch] line.
	mainBoardBytesBudget = 2_048
)

type leanBudgetExt struct{}

func (leanBudgetExt) AgentTools(context.Context, bool) (agents, assistantOnly []proto.Tool) {
	return nil, toolsNamed([]string{"computer_run", "computer_state", "browser_look", "browser_run"})
}

func (leanBudgetExt) CallTool(context.Context, string, string, string, json.RawMessage, bool) (proto.ToolResult, bool) {
	return proto.ToolResult{}, false
}

func (leanBudgetExt) ConnectorTool(string) bool { return false }
func (leanBudgetExt) AssistantSummary(context.Context, string, string) (string, bool) {
	return "", false
}
func (leanBudgetExt) AssistantLark(context.Context) (proto.AssistantLark, error) {
	return proto.AssistantLark{}, nil
}
func (leanBudgetExt) RecordNodeSent(context.Context, string, json.RawMessage) (any, error) {
	return nil, nil
}
func (leanBudgetExt) AnswerComputerElicit(context.Context, string, json.RawMessage) (map[string]any, error) {
	return nil, nil
}

func TestLeanBudgets(t *testing.T) {
	check := func(what string, got, budget int) {
		t.Helper()
		t.Logf("%s: %d (budget %d)", what, got, budget)
		if got > budget {
			t.Errorf("%s is %d, over its budget of %d: make room elsewhere instead of raising it", what, got, budget)
		}
	}
	check("assistant tools", len(toolNames), assistantToolsBudget)
	check("static core tools", len(coreTools), coreToolsBudget)
	check("Agents' always-listed tools", len((&Service{}).AgentTools()), agentToolsBudget)

	wire := func(tools []proto.Tool) int {
		t.Helper()
		n := 0
		for _, tool := range tools {
			b, err := json.Marshal(map[string]any{"name": tool.Name, "description": tool.Description, "input_schema": tool.InputSchema})
			if err != nil {
				t.Fatal(err)
			}
			n += len(b)
		}
		return n
	}
	eagerOf := func(catalog []proto.Tool) (eager []proto.Tool, hasDeferred bool) {
		for _, tool := range catalog {
			if tool.DeferLoading {
				hasDeferred = true
				continue
			}
			eager = append(eager, tool)
		}
		return eager, hasDeferred
	}
	withGateway := func(eager []proto.Tool, hasDeferred bool) []proto.Tool {
		if !hasDeferred {
			return eager
		}
		spec := prompts.Tool(prompts.PersonaCall)
		return append(slices.Clone(eager), proto.Tool{Name: spec.Name, Description: spec.Description, InputSchema: spec.InputSchema})
	}

	check("static core tools (wire bytes)", wire(toolsNamed(coreTools)), coreToolBytesBudget)
	mainSettings := prompts.Tool("main_persona_settings")
	check("Main's persona_settings (wire bytes)", wire([]proto.Tool{{Name: "persona_settings", Description: mainSettings.Description, InputSchema: mainSettings.InputSchema}}), mainSettingsToolBytesBudget)

	// Measure actual wire eager declarations (including ConditionTools, A2AToolNames and extensions)
	// across Main, Supervisor and standalone Worker so deferred regressions cannot bypass the budget.
	s, f := newQuietServiceOn(t, todoTestDB(t))
	s.SetExtensions(leanBudgetExt{})
	ctx := t.Context()

	mainCatalog := s.sessionMCPTools(ctx, "server", "conv1", true, false)
	mainEager, mainDeferred := eagerOf(mainCatalog)
	if !mainDeferred || !slices.ContainsFunc(mainCatalog, func(tool proto.Tool) bool { return assistantwire.IsConditionTool(tool.Name) }) {
		t.Fatal("main catalog lacked deferred condition tools")
	}
	check("main eager tools + persona_call (wire bytes)", wire(withGateway(mainEager, mainDeferred)), mainEagerWireBytesBudget)

	root := startTaskLeader(t, s, f)
	supCatalog := s.sessionMCPTools(ctx, "box", root.Agents[0].SessionID, false, false)
	supEager, supDeferred := eagerOf(supCatalog)
	if !supDeferred || !slices.ContainsFunc(supCatalog, func(tool proto.Tool) bool { return assistantwire.IsConditionTool(tool.Name) }) {
		t.Fatal("supervisor catalog lacked deferred condition tools")
	}
	check("a to-do supervisor's eager tools", len(supEager), leaderToolsBudget)
	check("a to-do supervisor's eager tools (wire bytes)", wire(supEager), leaderToolBytesBudget)
	check("a to-do supervisor's eager tools + persona_call (wire bytes)", wire(withGateway(supEager, supDeferred)), leaderEagerWireBytesBudget)

	workerCatalog := s.sessionMCPTools(ctx, "box", "standalone-worker", false, false)
	workerEager, workerDeferred := eagerOf(workerCatalog)
	if !workerDeferred ||
		!slices.ContainsFunc(workerCatalog, func(tool proto.Tool) bool { return assistantwire.IsConditionTool(tool.Name) }) ||
		!slices.ContainsFunc(workerCatalog, func(tool proto.Tool) bool { return assistantwire.IsA2ATool(tool.Name) }) {
		t.Fatal("standalone worker catalog lacked deferred condition or A2A tools")
	}
	check("a standalone worker's eager tools", len(workerEager), workerEagerToolsBudget)
	check("a standalone worker's eager tools + persona_call (wire bytes)", wire(withGateway(workerEager, workerDeferred)), workerToolBytesBudget)

	for _, n := range []int{1, 10, 40} {
		rows := make([]turnctx.BoardRow, n)
		for i := range rows {
			rows[i] = turnctx.BoardRow{ID: fmt.Sprintf("todo_%016x", i), Title: "Make the export job stream its rows to the archive",
				Phase: assistantwire.TodoPhaseWorking, Actor: assistantwire.TodoNextActorSupervisor, Since: time.Date(2026, 12, 15, 9, i, 0, 0, time.UTC),
				Check: time.Date(2026, 12, 15, 11, 0, 0, 0, time.UTC)}
			if i%4 == 0 {
				rows[i].Decision = "dec_0a1b2c3d"
			}
		}
		var book turnctx.Book
		board, _ := book.BoardTurn("main", rows)
		check(fmt.Sprintf("Main's whole board, %d open to-dos (bytes)", n), len(board), mainBoardBytesBudget)
	}

	handoff := prompts.RenderTaskHandoff(prompts.TaskHandoff{MCP: true})
	if handoff != "" {
		t.Fatal("the worker with MCP received terminal instructions")
	}
	// Budget the single English prompt with the longer reply-language name.
	const replyLanguage = "Simplified Chinese"
	standing := prompts.AssistantRules{Language: replyLanguage}
	check("bare standing rules (bytes)", len(prompts.RenderAssistantRules(standing)), bareStandingRulesBytesBudget)
	standing.WorkGuide, standing.LarkCLI = true, true
	check("standing rules with optional guidance (bytes)", len(prompts.RenderAssistantRules(standing)), standingRulesWithGuidanceBytesBudget)
	check("worker role (bytes)", len(prompts.RenderTaskWorker()), workerRoleBytesBudget)
	check("supervisor role (bytes)", len(prompts.RenderTaskLeader(replyLanguage)), supervisorRoleBytesBudget)
}
