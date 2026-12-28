package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/sessioncap"
	"github.com/shannon0321/jarvis/server/internal/assistant/turnctx"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/roomstore"
	"github.com/shannon0321/jarvis/server/internal/mcpserver"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/toolpriority"
)

// These ceilings track what conversations carry in every request, measured with a knowledge store mounted as live
// sessions have it. Keep the static prompts and schemas lean.
const (
	bareStandingRulesBytesBudget         = 2_123
	standingRulesWithGuidanceBytesBudget = 2_414
	// assistantToolsBudget caps the assistant conversation's total builtin tool list (toolNames). The owner asked for
	// schedule_update, which edits a routine or follow-up in place; it loads through persona_call, not up front.
	assistantToolsBudget = 21
	// agentToolsBudget: the Agents' own tools an Agent always lists (AgentTools).
	agentToolsBudget = 1
	// Main's eager tools (its floor including tool_info and table, sessioncap) and their wire bytes
	// ({name, description, input_schema} as JSON) with persona_call's deferred names and Main's larger persona_settings schema.
	mainEagerToolsBudget     = 14
	mainEagerWireBytesBudget = 21_600
	// A shared chat's conversation: the chat's tools and what checking something for a colleague takes, tool_info and
	// persona_call.
	roomEagerToolsBudget     = 13
	roomEagerWireBytesBudget = 19_400
	// A scheduled task's run: the patrol's tools, tool_info, and persona_call.
	scheduledEagerToolsBudget     = 10
	scheduledEagerWireBytesBudget = 14_000
	// Role text in the first-message context block, in bytes.
	workerRoleBytesBudget     = 210
	supervisorRoleBytesBudget = 611
	// The Supervisor Agent's eager review tools (including tool_info) and full wire declaration (including persona_call).
	leaderToolsBudget          = 10
	leaderToolBytesBudget      = 9_200
	leaderEagerWireBytesBudget = 10_400
	// A standalone worker Agent's actual eager tools (report_to_supervisor, tool_info, knowledge reads) and wire bytes
	// with persona_call (ConditionTools and A2AToolNames stay behind persona_call).
	workerEagerToolsBudget = 4
	workerToolBytesBudget  = 5_400
	// mainSettingsToolBytesBudget: Main's persona_settings declaration in wire bytes; its launcher and connection
	// details and every key's schema are behind describe (progressive disclosure), so it must not grow back.
	mainSettingsToolBytesBudget = 1_650
	// mainBoardBytesBudget: Main's whole board of open work, the most a message to the main conversation carries of it
	// (on its first turn, after a compaction and every turnctx.BoardEvery turns; otherwise its changes or nothing),
	// with 40 open to-dos. It replaces the [Tasks Watch] line.
	mainBoardBytesBudget = 2_048
)

type leanBudgetExt struct{ androidTools int }

func (e leanBudgetExt) AgentTools(context.Context, bool) (agents, assistantOnly []proto.Tool) {
	assistantOnly = toolsNamed([]string{"computer_run", "computer_state", "browser_look", "browser_run"})
	for i := range e.androidTools {
		assistantOnly = append(assistantOnly, proto.Tool{Name: fmt.Sprintf("android_action_%02d", i)})
	}
	return nil, assistantOnly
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
	eagerOf := func(catalog []proto.Tool) (eager []proto.Tool, deferredNames []string) {
		for _, tool := range catalog {
			if tool.DeferLoading {
				deferredNames = append(deferredNames, tool.Name)
				continue
			}
			eager = append(eager, tool)
		}
		return eager, deferredNames
	}
	withGateway := func(eager []proto.Tool, deferredNames []string) []proto.Tool {
		if len(deferredNames) == 0 {
			return eager
		}
		return append(slices.Clone(eager), mcpserver.PersonaCallDeclaration(deferredNames))
	}

	mainSettings := prompts.Tool("main_persona_settings")
	check("Main's persona_settings (wire bytes)", wire([]proto.Tool{{Name: "persona_settings", Description: mainSettings.Description, InputSchema: mainSettings.InputSchema}}), mainSettingsToolBytesBudget)

	// Measure actual wire eager declarations (including ConditionTools, A2AToolNames and extensions)
	// across Main, Supervisor and standalone Worker so deferred regressions cannot bypass the budget.
	s, f := newQuietServiceOn(t, todoTestDB(t))
	s.SetExtensions(leanBudgetExt{})
	rulesKnowledge(t, s)
	ctx := t.Context()

	mainCatalog := s.sessionMCPTools(ctx, "server", "conv1", true, false)
	mainEager, mainDeferred := eagerOf(mainCatalog)
	if !slices.ContainsFunc(mainDeferred, assistantwire.IsConditionTool) {
		t.Fatal("main catalog lacked deferred condition tools")
	}
	check("main eager tools", len(mainEager), mainEagerToolsBudget)
	check("main eager tools + persona_call (wire bytes)", wire(withGateway(mainEager, mainDeferred)), mainEagerWireBytesBudget)
	checkMainAgy := func(label string, eager []proto.Tool, deferred []string) {
		t.Helper()
		declarations := withGateway(eager, deferred)
		bytes := 0
		for _, tool := range declarations {
			bytes += toolpriority.AgyDeclaredSize(tool.Name, tool.Description, tool.InputSchema)
		}
		// The declaration list adds its brackets and commas to the per-tool weights.
		check(label+" (AGY bytes)", bytes+len(declarations)+1, toolpriority.AgyDeclareBytes)
		_, role := wiringTools(t, s, "main")
		t.Logf("%s: OverflowCount=%d", label, role.OverflowCount)
		if role.OverflowCount != 0 || role.EagerBytes != bytes {
			t.Errorf("%s: Wiring reports %d bytes and %d overflow; want %d bytes and zero overflow", label, role.EagerBytes, role.OverflowCount, bytes)
		}
		view := (toolPolicyCompiler{s}).view(ctx, sessioncap.KindMain, nil)
		if wireBytes := wire(declarations); view.AgyBytes != bytes || view.EagerBytes != wireBytes {
			t.Errorf("%s: policy view reports %d AGY / %d wire bytes; want %d / %d", label, view.AgyBytes, view.EagerBytes, bytes, wireBytes)
		}
	}
	checkMainAgy("main", mainEager, mainDeferred)
	s.SetExtensions(leanBudgetExt{androidTools: 36})
	androidEager, androidDeferred := eagerOf(s.sessionMCPTools(ctx, "server", "conv1", true, false))
	if len(androidDeferred) != len(mainDeferred)+36 || len(androidEager) != len(mainEager) {
		t.Fatal("the Android catalog did not add 36 deferred tools")
	}
	if gateway := mcpserver.PersonaCallDeclaration(androidDeferred); !strings.Contains(gateway.Description, "android_* (36)") {
		t.Fatalf("persona_call did not index the Android tools: %q", gateway.Description)
	}
	checkMainAgy("main with 36 deferred Android tools", androidEager, androidDeferred)
	s.SetExtensions(leanBudgetExt{})

	chats, ok := roomstore.Of(s.store())
	if !ok {
		t.Fatal("no rooms store")
	}
	if _, err := chats.Create(ctx, roomstore.Room{ID: "room_000000000000000000000001", Host: "side_000000000000000000000001", Created: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := chats.SetSession(ctx, "room_000000000000000000000001", "chat"); err != nil {
		t.Fatal(err)
	}
	s.roomAgent.Changed()
	chat, chatDeferred := eagerOf(s.sessionMCPTools(ctx, "server", "chat", true, false))
	check("a shared chat's eager tools", len(chat), roomEagerToolsBudget)
	check("a shared chat's eager tools + persona_call (wire bytes)", wire(withGateway(chat, chatDeferred)), roomEagerWireBytesBudget)
	chatAGY := 0
	for _, tool := range withGateway(chat, chatDeferred) {
		chatAGY += toolpriority.AgyDeclaredSize(tool.Name, tool.Description, tool.InputSchema)
	}
	check("a shared chat (AGY bytes)", chatAGY+len(chat)+2, toolpriority.AgyDeclareBytes)

	s.originSet(ctx, "server", "patrol", OriginTask, "patrol", "")
	scheduled, scheduledDeferred := eagerOf(s.sessionMCPTools(ctx, "server", "patrol", true, false))
	check("a scheduled run's eager tools", len(scheduled), scheduledEagerToolsBudget)
	check("a scheduled run's eager tools + persona_call (wire bytes)", wire(withGateway(scheduled, scheduledDeferred)), scheduledEagerWireBytesBudget)

	root := startTaskLeader(t, s, f)
	supCatalog := s.sessionMCPTools(ctx, "box", root.Agents[0].SessionID, false, false)
	supEager, supDeferred := eagerOf(supCatalog)
	if !slices.ContainsFunc(supDeferred, assistantwire.IsConditionTool) {
		t.Fatal("supervisor catalog lacked deferred condition tools")
	}
	check("a to-do supervisor's eager tools", len(supEager), leaderToolsBudget)
	check("a to-do supervisor's eager tools (wire bytes)", wire(supEager), leaderToolBytesBudget)
	check("a to-do supervisor's eager tools + persona_call (wire bytes)", wire(withGateway(supEager, supDeferred)), leaderEagerWireBytesBudget)

	workerCatalog := s.sessionMCPTools(ctx, "box", "standalone-worker", false, false)
	workerEager, workerDeferred := eagerOf(workerCatalog)
	if !slices.ContainsFunc(workerDeferred, assistantwire.IsConditionTool) || !slices.ContainsFunc(workerDeferred, assistantwire.IsA2ATool) {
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
	check("worker role (bytes)", len(prompts.RenderTaskWorker()), workerRoleBytesBudget)
	for _, canPlan := range []bool{false, true} {
		label := fmt.Sprintf(" (CanPlan=%t, bytes)", canPlan)
		standing := prompts.AssistantRules{Language: replyLanguage, SupervisorsCanPlan: canPlan}
		check("bare standing rules"+label, len(prompts.RenderAssistantRules(standing)), bareStandingRulesBytesBudget)
		standing.LarkCLI = true
		check("standing rules with optional guidance"+label, len(prompts.RenderAssistantRules(standing)), standingRulesWithGuidanceBytesBudget)
		leader := prompts.TaskLeader{Language: replyLanguage, CanPlan: canPlan}
		check("supervisor role"+label, len(prompts.RenderTaskLeader(leader)), supervisorRoleBytesBudget)
	}
}
