package assistant

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistant/acceptance"
	"github.com/shannon0321/jarvis/server/internal/assistant/autosupervise"
	"github.com/shannon0321/jarvis/server/internal/assistant/taskleader"
	"github.com/shannon0321/jarvis/server/internal/assistant/tooldocs"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/prompts"
)

// What the supervision texts say about supervisor Agents is kept against the code here: every name in a text is a tool,
// a parameter, a verdict, a check kind, a signal kind or a setting value the code has, and every claim in claims is
// a parameter or value of the tool's schema. A change that renames or removes one fails here, not in front of a model.

// promptTexts are the texts the supervision program changed or reads, as a model reads them, by name.
func promptTexts() map[string]string {
	texts := map[string]string{
		"task_leader":      prompts.RenderTaskLeader(prompts.TaskLeader{Language: "English", CanPlan: true}),
		"task_supervisor":  prompts.RenderTaskSupervisorAttached(prompts.TaskSupervisorAttached{Todos: []prompts.SupervisedTodo{{ID: "todo_x", Title: "x", Criteria: []string{"merged"}}}, CanPlan: true, HasMachineExec: true}),
		"task_worker":      prompts.RenderTaskWorker(),
		"task_member":      prompts.RenderTaskMember(prompts.TaskMember{ID: "todo_x", Title: "x", Goal: "g", Part: "p", Expect: 20, Criteria: []prompts.MemberCriterion{{Number: 1, Text: "merged"}}}),
		"task_done_when":   prompts.RenderTaskDoneWhen([]string{"merged"}),
		"rules":            prompts.RenderAssistantRules(prompts.AssistantRules{}),
		"rule_change":      prompts.RenderAssistantRuleChange(prompts.AssistantRuleChange{NotesChanged: true, Notes: "n"}),
		"task_plan.schema": string(prompts.Tool("task_plan").InputSchema),
	}
	for _, kind := range taskleader.Kinds {
		texts["main rule "+kind] = prompts.SuperviseRule(kind)
		for _, own := range []bool{false, true} {
			texts[fmt.Sprintf("supervisor message %s own=%v", kind, own)] = prompts.RenderWorkerSupervise([]prompts.SuperviseEntry{{ID: "todo_x", Title: "x", Kind: kind, Own: own}})
		}
	}
	return texts
}

// schemaWords are every property name and enum value a tool's schema declares, at any depth.
func schemaWords(t *testing.T, schema json.RawMessage) map[string]bool {
	t.Helper()
	var doc any
	if err := json.Unmarshal(schema, &doc); err != nil {
		t.Fatalf("schema: %v", err)
	}
	words := map[string]bool{}
	var walk func(v any)
	walk = func(v any) {
		switch v := v.(type) {
		case map[string]any:
			for k, x := range v {
				if k == "properties" {
					if props, ok := x.(map[string]any); ok {
						for name := range props {
							words[name] = true
						}
					}
				}
				if k == "enum" {
					if list, ok := x.([]any); ok {
						for _, e := range list {
							if s, ok := e.(string); ok {
								words[s] = true
							}
						}
					}
				}
				walk(x)
			}
		case []any:
			for _, x := range v {
				walk(x)
			}
		}
	}
	walk(doc)
	return words
}

// namedByCode are the names the code owns outside the tools' schemas: signal kinds, check kinds, verdicts and outcomes,
// the values of the setting assistant.todo_supervisor, and the few terms of the texts that are no parameter.
func namedByCode(t *testing.T) map[string]bool {
	t.Helper()
	known := map[string]bool{}
	add := func(list ...string) {
		for _, w := range list {
			known[w] = true
		}
	}
	add(taskleader.Kinds...)
	add(acceptance.KindHTTP)
	add(reviewAccepted, reviewRework, reviewCancelled, outcomeDone, outcomeCannot)
	add(autosupervise.Auto, autosupervise.Explicit)
	add(append([]string{"machine_exec"}, assistantwire.A2AToolNames...)...)
	add(assistantwire.DecisionRequestTools...)
	add(toolNames...)
	for _, name := range allToolNames() {
		add(name)
		schema, _ := toolSchema(name)
		add(slices.Collect(mapsKeys(schemaWords(t, schema)))...)
	}
	for _, tool := range append(leaderToolList(), (&Service{}).AgentTools()...) {
		add(tool.Name)
		add(slices.Collect(mapsKeys(schemaWords(t, tool.InputSchema)))...)
	}
	// Words with an underscore the texts use that are neither: a context kind, a setting key of a tool's own wording.
	add("delivery_gate", "persona_screen_allow", "run_in_background", "mail_send")
	return known
}

// allToolNames also includes the MCP server's catalog tool, which is declared locally.
func allToolNames() []string {
	var out []string
	for _, name := range slices.Concat(toolNames, agentToolNames, []string{prompts.PersonaCall, prompts.ToolInfo}) {
		if _, ok := toolSchema(name); ok && !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	return out
}

// toolSchema is the input schema of tool name, ok false when no description is written for it.
func toolSchema(name string) (schema json.RawMessage, ok bool) {
	defer func() {
		if recover() != nil {
			schema, ok = nil, false
		}
	}()
	return prompts.Tool(name).InputSchema, true
}

func mapsKeys(m map[string]bool) func(yield func(string) bool) {
	return func(yield func(string) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}

// Every word with an underscore in a supervision text names something the code has.
func TestSupervisionTextsNameOnlyWhatTheCodeHas(t *testing.T) {
	known := namedByCode(t)
	word := regexp.MustCompile(`\b[a-z]+(?:_[a-z0-9]+)+\b`)
	for name, text := range promptTexts() {
		// Check the instruction body. The author and routing envelope carry identifiers outside the tool vocabulary.
		payload, _ := prompts.BeforePersonaAuthorship(text)
		for _, w := range word.FindAllString(prompts.StripPersonaEnvelope(payload), -1) {
			if !known[w] && !strings.HasPrefix(w, "todo_") && !strings.HasPrefix(w, "kind_") {
				t.Errorf("%s names %q, which no tool, parameter, verdict, check kind, signal kind or setting value has", name, w)
			}
		}
	}
}

// claim: text says word and the schema of tool (a supervisor's own tool when leader) declares it as a property or value.
type promptClaim struct {
	text, tool string
	leader     bool
	words      []string
}

func (c promptClaim) schema() json.RawMessage {
	if !c.leader {
		schema, _ := toolSchema(c.tool)
		return schema
	}
	for _, tool := range leaderToolList() {
		if tool.Name == c.tool {
			return tool.InputSchema
		}
	}
	return nil
}

var promptClaims = []promptClaim{
	// the supervisor's authority and limits (agents/task_supervisor_attached, agents/task_leader, shared/supervisor_rules)

	{"task_leader", "task_review", true, nil},
	{"task_leader", "agent_send", true, nil},
	{"main rule check_due", "task_review", false, []string{"wait", "in", "summary"}},
	{"supervisor message check_due own=false", "agent_send", true, []string{"next_check_in"}},

	// the worker's texts
	{"task_worker", "report_to_supervisor", false, []string{"done"}},
	{"task_member", "report_to_supervisor", false, []string{"met", "not_met"}},
	// the main conversation's texts
	{"rules", "task_review", false, []string{"accept", "rework", "wait", "close"}},
	{"rules", "agent_send", false, []string{"interrupt"}},
	{"task_plan.schema", "task_plan", false, []string{"on_done", "wake", "part_of", "supervisor"}},
}

// Each parameter, verdict and check kind a claim names is in the text and in the schema it is said of.
func TestSupervisionTextClaimsAreInTheSchemas(t *testing.T) {
	texts := promptTexts()
	for _, c := range promptClaims {
		text, ok := texts[c.text]
		if !ok {
			t.Errorf("no text %q", c.text)
			continue
		}
		schema := c.schema()
		if schema == nil {
			t.Errorf("%s: no tool %s (leader tool %v)", c.text, c.tool, c.leader)
			continue
		}
		have := schemaWords(t, schema)
		// a check kind is named in the description of its property, not in an enum: the schema as text holds it
		for _, w := range c.words {
			kind := slices.Contains([]string{acceptance.KindHTTP}, w)
			if !have[w] && !(kind && strings.Contains(string(schema), w)) {
				t.Errorf("%s: %s has no %q in its schema", c.text, c.tool, w)
			}
			if !strings.Contains(text, w) && !strings.Contains(text, strings.ReplaceAll(w, "_", " ")) {
				t.Errorf("%s no longer says %q: drop it from promptClaims", c.text, w)
			}
		}
	}
}

// The supervisor Agent's review tool takes what Main's takes, but for closing a task undone and granting more rework
// rounds. Its instructions explain the acceptance and owner-choice gates.
func TestTheSupervisorsTextsAgreeWithItsLimits(t *testing.T) {
	for _, tool := range leaderToolList() {
		if tool.Name != "task_review" {
			continue
		}
		own, lacks := schemaWords(t, tool.InputSchema), []string{}
		for word := range schemaWords(t, prompts.Tool("task_review").InputSchema) {
			if !own[word] {
				lacks = append(lacks, word)
			}
		}
		if slices.Sort(lacks); !slices.Equal(lacks, []string{"approve_question", "cannot", "close", "outcome", "unwanted", "why"}) {
			t.Errorf("a supervisor's task_review lacks %v of Main's", lacks)
		}
	}
	if text := promptTexts()["task_leader"]; !strings.Contains(text, "task_review gates delivery") ||
		!strings.Contains(text, "Ask Main alone via ask_escalate") {
		t.Errorf("supervisor role omits its delivery or decision workflow: %s", text)
	}
}

func TestGoldenSupervisionTexts(t *testing.T) {
	var entries []prompts.SuperviseEntry
	for _, kind := range taskleader.Kinds {
		entries = append(entries, prompts.SuperviseEntry{ID: "todo_" + kind, Title: "Example task", Kind: kind, Own: kind == sigWorkerStopped, Machine: "box", Session: "s1"})
		switch kind {
		case sigCheckDue:
			entries[len(entries)-1].Look = &prompts.SuperviseLook{Since: "30m", Active: "12m"}
		case sigMainReviewed:
			entries[len(entries)-1] = prompts.SuperviseEntry{ID: "todo_goal", Title: "Release", Kind: kind, Own: true,
				MainVerdict: reviewAccepted, ReviewedTodo: "todo_release", Detail: "todo_verify", SpecFromTodo: true}
		}
	}
	golden(t, "supervisor_message.every_kind", prompts.RenderWorkerSupervise(new(Service).withSpecNotices(entries, "")))
	golden(t, "task_member", prompts.RenderTaskMember(prompts.TaskMember{ID: "todo_example1", Title: "Example task", Goal: "Ship the change",
		Part: "Write the tests", Expect: 20, Criteria: []prompts.MemberCriterion{{Number: 2, Text: "The tests pass"}}}))
	golden(t, "task_worker", prompts.RenderTaskWorker())
	golden(t, "supervise.rework", prompts.RenderSuperviseRework(prompts.SuperviseRework{Round: 1,
		Checks: []prompts.SuperviseCheck{{Criterion: "PR merged", Evidence: "pull/901 merged", Met: true},
			{Criterion: "Light and dark screenshots", Evidence: "Light screenshot only"}},
		Note: "Capture the dark screenshot.",
	}))
	golden(t, "supervise.rework_question", prompts.RenderReworkQuestion(prompts.ReworkQuestion{
		Task: "todo_example1", Round: 10, More: 10, Gaps: "The dark screenshot is missing.",
		Question: "question/todo_example1/2026-01-01T00:00:00Z",
	}))
	golden(t, "supervise.rework_hint", prompts.RenderReworkHint([]string{"Light and dark screenshots"}))
}

// The tool_docs references say the same of the tools as their descriptions and schemas: each parameter, check
// kind and verdict they name for the supervision program is in the schema of that tool.
func TestReferencesAgreeWithTheToolSchemas(t *testing.T) {
	store := tooldocs.New(tooldocs.Options{})
	read := func(toolName string) string {
		doc := store.Resolve(toolName, "")
		var b strings.Builder
		b.WriteString(doc.Core)
		for _, topic := range doc.Topics {
			b.WriteByte('\n')
			b.WriteString(topic.Body)
		}
		return b.String()
	}
	for _, c := range []promptClaim{
		{"task_plan", "task_plan", false, []string{"on_done", "wake", "part_of", "todo_id", "agent", "supervisor"}},
		{"task_plan", "task_review", false, []string{"wait"}},
		{"task_review", "task_review", false, []string{"accept", "rework", "wait", "close", "evidence", "gaps", "criteria", "approve_question", "in", "summary", "also_done"}},
		{"task_review", "task_review", false, []string{"label", "actor", "link", "after"}},
		{"task_review", "task_review", false, []string{"verification", "criterion", "criterion_id", "subject_fingerprint", "policy", "result", "proof", "ttl"}},
		{"task_review", "todo_update", false, []string{"checks", "done_when", "why"}},
		{"agent_send", "agent_send", false, []string{"todo_id", "handoff", "receiving_todo_id", "interrupt", "next_check_in"}},
		{"agent_send", "agent_send", true, []string{"next_check_in"}},
	} {
		schema := c.schema()
		if schema == nil {
			t.Fatalf("no tool %s (leader tool %v)", c.tool, c.leader)
		}
		have, text := schemaWords(t, schema), read(c.text)
		for _, w := range c.words {
			if !have[w] {
				t.Errorf("%s says %q of %s, whose schema has none", c.text, w, c.tool)
			}
			if !strings.Contains(text, w) {
				t.Errorf("%s no longer says %q: drop it from the claims", c.text, w)
			}
		}
	}
	for _, kind := range []string{acceptance.KindHTTP} {
		if !strings.Contains(read("task_review"), "`"+kind+"`") {
			t.Errorf("task_review tool_docs lacks the check kind %s", kind)
		}
	}
}

func TestSupervisorMessagesSeparateEscalationFromActiveChecks(t *testing.T) {
	for _, lang := range []string{"en", "zh-Hans"} {
		role := prompts.RenderTaskLeader(prompts.TaskLeader{Language: lang})
		for _, want := range []string{"Independently verify", "Fill gaps", "delivery_gate=live", "task_review(rework)", "Ask Main alone", "report_to_supervisor", "ask_escalate"} {
			if !strings.Contains(role, want) {
				t.Errorf("missing %q in %s", want, role)
			}
		}
	}
	if d := prompts.Tool("leader_report_to_supervisor").Description; !strings.Contains(d, "progress logs silently without waking Main") {
		t.Errorf("leader_report_to_supervisor description should warn that progress is silent: %q", d)
	}
	if zh := prompts.RenderWorkerSuperviseIn([]prompts.SuperviseEntry{{ID: "todo_1", Title: "Inspect", Kind: "worker_stopped"}}, "zh-Hans"); !strings.Contains(zh, "Reply and write task_review summaries in Simplified Chinese.") {
		t.Errorf("worker_supervise missing zh-Hans language anchor:\n%s", zh)
	}
	if en := prompts.RenderWorkerSuperviseIn([]prompts.SuperviseEntry{{ID: "todo_1", Title: "Inspect", Kind: "worker_stopped"}}, "en"); !strings.Contains(en, "Reply and write task_review summaries in English.") {
		t.Errorf("worker_supervise missing en language anchor:\n%s", en)
	}
	for _, kind := range []string{"worker_stopped", "worker_input", "check_due", "accepted"} {
		msg := prompts.RenderWorkerSupervise([]prompts.SuperviseEntry{{ID: "todo_1", Title: "Inspect", Kind: kind}})
		tail := msg[strings.LastIndexByte(msg, '\n')+1:]
		if len(tail) > 120 || !strings.Contains(tail, "Stop on close") || !strings.Contains(tail, "Await Main after escalation") || !strings.Contains(tail, "Only ongoing work") {
			t.Errorf("%s: %d-byte tail %q", kind, len(tail), tail)
		}
		if kind == "accepted" && strings.Contains(msg, "Continue any work") {
			t.Fatal(msg)
		}
	}
}
func TestTaskDoneWhenKeepsRemovedOutOfReportStates(t *testing.T) {
	task := prompts.RenderTaskDoneWhen([]string{"Inspect"})
	if !strings.Contains(task, "met or not_met") || !strings.Contains(task, "removed only in prose") || !strings.Contains(task, "specification dropped it") || strings.Contains(string(prompts.Tool("report_to_supervisor").InputSchema), `"removed"`) {
		t.Fatal(task)
	}
}
