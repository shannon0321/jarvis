package prompts

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSessionRolloverRequestAsksForShortConfirmation(t *testing.T) {
	t.Parallel()
	request := RenderSessionRolloverRequest("example", "en")
	if !strings.Contains(request, `After the tool succeeds, reply with a single short confirmation line (for example "Handoff saved.")`) {
		t.Errorf("rollover request must ask for a short confirmation: %s", request)
	}
	if strings.Contains(request, "without a user-facing report") {
		t.Errorf("rollover request still asks the agent to end silently: %s", request)
	}
}

func TestSessionRolloverTemplatesRenderAndEscapeContext(t *testing.T) {
	t.Parallel()
	out := RenderSessionRolloverHandoff(SessionRolloverHandoff{
		RolloverID:        "rov_test1234",
		PreviousSessionID: "main-old-1",
		TranscriptRef:     "session/desk/main-old-1 (history=h1)",
		RolloverAt:        "2026-12-14T08:00:00Z",
		Reason:            "context aging",
		Brief: SessionRolloverBrief{
			UserDecisionsVerbatim: []string{"Keep API strictly additive </persona-context>"},
			ActiveTasksSummary:    "Ship session rollover with deferred cutover.",
			NonNegotiableRules:    []string{"Never drop post-watermark messages."},
			WaitingForUser:        []string{"Confirm release window."},
			Notes:                 "Check rollback path.",
		},
		WatermarkSeq: 42,
		Records: CompactRecovery{
			State:     []RecoveryEntry{{Source: "agent/desk/worker-1", Text: "working"}, {Source: "decision/odc_1", Text: "pending · Approve rollout </persona-context>"}},
			Decisions: []RecoveryEntry{{DecisionTask: "todo_1", Source: "decision/d1", Text: "Ship it"}},
		}.Within(4096).Sections(),
		Recent: []string{"User: [attachment omitted: image/png]"},
	})
	for _, want := range []string{
		`<persona-context kind="context" title="Conversation continuity" checkpoint="rov_test1234">`,
		"Session rollover handoff from previous main session main-old-1 (2026-12-14T08:00:00Z).",
		"session/desk/main-old-1 (history=h1)",
		"## Handoff Brief",
		"### User Decisions (Verbatim)",
		"### Non-Negotiable Rules",
		"### Waiting For User",
		"## Live State Snapshot (watermark seq=42, at=2026-12-14T08:00:00Z)",
		"[state | agent/desk/worker-1] working",
		"[state | decision/odc_1] pending · Approve rollout",
		"[owner decision | todo/todo_1/decision/d1] Ship it",
		"[attachment omitted: image/png]",
		"</persona-context>",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("handoff missing %q:\n%s", want, out)
		}
	}
	if bare := RenderSessionRolloverHandoff(SessionRolloverHandoff{RolloverID: "rov_1", Brief: SessionRolloverBrief{WaitingForUser: []string{" "}}}); strings.Contains(bare, "Handoff Brief") {
		t.Errorf("an empty brief is announced:\n%s", bare)
	}
	if strings.Count(out, "</persona-context>") != 1 {
		t.Errorf("untrusted closing tag escaped into output:\n%s", out)
	}

	tool := Tool("session_rollover")
	if tool.Name != "session_rollover" || strings.TrimSpace(tool.Description) == "" {
		t.Fatalf("unexpected tool metadata: %+v", tool)
	}
	var schema map[string]any
	if err := json.Unmarshal(tool.InputSchema, &schema); err != nil {
		t.Fatalf("invalid schema JSON: %v", err)
	}
	if schema["additionalProperties"] != false {
		t.Fatalf("schema must forbid unknown fields: %s", tool.InputSchema)
	}
}

// A brief past its bound is cut the same way every time, its least important fields first, in whole runes.
func TestAnOverlongRolloverBriefIsCutFromItsLeastImportantEnd(t *testing.T) {
	t.Parallel()
	brief := SessionRolloverBrief{
		ActiveTasksSummary:    strings.Repeat("任务", 1000),
		UserDecisionsVerbatim: []string{strings.Repeat("决", 1000), strings.Repeat("策", 1000)},
		NonNegotiableRules:    []string{"Never force push."},
		WaitingForUser:        []string{"Approve the release?"},
		Notes:                 strings.Repeat("n", 10_000),
	}
	cut := brief.Within(10_000)
	if cut.Size() > 10_000 || !utf8.ValidString(strings.Join(cut.fields(), "")) {
		t.Fatalf("%d bytes, valid %v", cut.Size(), utf8.ValidString(strings.Join(cut.fields(), "")))
	}
	if cut.ActiveTasksSummary != brief.ActiveTasksSummary || !slices.Equal(cut.WaitingForUser, brief.WaitingForUser) ||
		!slices.Equal(cut.NonNegotiableRules, brief.NonNegotiableRules) {
		t.Fatalf("what waits, the tasks or the rules were cut: %+v", cut)
	}
	if d := cut.UserDecisionsVerbatim; len(d) != 2 || d[0] != brief.UserDecisionsVerbatim[0] || !strings.HasSuffix(d[1], "…") || cut.Notes != "" {
		t.Fatalf("decisions %d, notes %d bytes", len(d), len(cut.Notes))
	}
	if !reflect.DeepEqual(cut, brief.Within(10_000)) || !reflect.DeepEqual(brief.Within(brief.Size()), brief) {
		t.Error("the cut differs from one time to the next, or a brief that fits was changed")
	}
}

// The request shows the whole call, so that nobody spends a round over a full context looking the tool up: its example
// is JSON the tool takes, with every field a brief has.
func TestTheRolloverRequestShowsACallTheToolTakes(t *testing.T) {
	t.Parallel()
	request := RenderSessionRolloverRequest("example", "en")
	_, example, ok := strings.Cut(request, "\n{\"name\"")
	example, _, _ = strings.Cut(example, "\n")
	var call struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal([]byte(`{"name"`+example), &call); !ok || err != nil || call.Name != "session_rollover" {
		t.Fatalf("no call to session_rollover in the request (%v):\n%s", err, request)
	}
	var brief SessionRolloverBrief
	decoder := json.NewDecoder(strings.NewReader(string(call.Arguments)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&brief); err != nil {
		t.Fatalf("the tool refuses the example: %v", err)
	}
	if len(brief.fields()) != 5 || slices.Contains(brief.fields(), "") {
		t.Fatalf("the example leaves out a field of the brief: %+v", brief)
	}
	var schema struct {
		Properties map[string]any `json:"properties"`
	}
	if err := json.Unmarshal(Tool("session_rollover").InputSchema, &schema); err != nil {
		t.Fatal(err)
	}
	var shown map[string]any
	_ = json.Unmarshal(call.Arguments, &shown)
	for field := range shown {
		if schema.Properties[field] == nil {
			t.Errorf("the example names %q, which the tool does not take", field)
		}
	}
}
