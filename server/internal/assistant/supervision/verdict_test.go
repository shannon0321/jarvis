package supervision

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestReadVerdictDecodesEachVerb(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, in string
		check    func(*testing.T, Verdict)
	}{
		{"accept", `{"todo_id":" todo_1 ","accept":{"evidence":[{"criterion":1,"proof":"go test: PASS"},{"criterion":2,"proof":"seen"}],"also_done":["  tidy ","",""]}}`,
			func(t *testing.T, v Verdict) {
				if v.TodoID != "todo_1" || len(v.Accept.Evidence) != 2 || v.Accept.Evidence[1] != (Proof{Criterion: 2, Proof: "seen"}) ||
					!reflect.DeepEqual(v.Accept.AlsoDone, []string{"tidy"}) {
					t.Fatalf("accept: %+v", v)
				}
			}},
		{"rework", `{"todo_id":"todo_1","rework":{"gaps":["  a ","b",""],"member":" s2 "}}`,
			func(t *testing.T, v Verdict) {
				if !reflect.DeepEqual(v.Rework.Gaps, []string{"a", "b"}) || v.Rework.Member != "s2" {
					t.Fatalf("rework: %+v", v.Rework)
				}
			}},
		{"wait", `{"todo_id":"todo_1","wait":{"for":" CI ","until":"3d","source":" https://example.org/pull/1 "}}`,
			func(t *testing.T, v Verdict) {
				if v.Wait.For != "CI" || v.Wait.Until != "3d" || v.Wait.Source != "https://example.org/pull/1" {
					t.Fatalf("wait: %+v", v.Wait)
				}
			}},
		{"close", `{"todo_id":"todo_1","close":{"outcome":" cannot ","why":" no access "}}`,
			func(t *testing.T, v Verdict) {
				if v.Close.Outcome != CloseCannot || v.Close.Why != "no access" {
					t.Fatalf("close: %+v", v.Close)
				}
			}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			v, err := ReadVerdict(json.RawMessage(tc.in))
			if err != nil {
				t.Fatal(err)
			}
			tc.check(t, v)
		})
	}
}

func TestReadVerdictRefusals(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, in, want string }{
		{"not json", `nope`, "exactly one of accept, rework, wait or close"},
		{"an unknown field", `{"todo_id":"t","accept":{"evidence":[{"criterion":1,"proof":"x"}]},"note":"ok"}`, `unknown field "note"`},
		{"an unknown field of a verb", `{"todo_id":"t","rework":{"gaps":["a"],"rework_kind":"external_input"}}`, `unknown field "rework_kind"`},
		{"retired escalation", `{"todo_id":"t","escalate":{"question":"Q?"}}`, `unknown field "escalate"`},
		{"an old verdict", `{"todo_id":"t","verdict":"accepted"}`, `unknown field "verdict"`},
		{"no todo", `{"close":{"outcome":"cannot","why":"x"}}`, "todo_id is missing"},
		{"a blank todo", `{"todo_id":"  ","close":{"outcome":"cannot","why":"x"}}`, "todo_id is missing"},
		{"no verb", `{"todo_id":"t"}`, "this call gives 0"},
		{"two verbs", `{"todo_id":"t","rework":{"gaps":["a"]},"close":{"outcome":"cannot","why":"x"}}`, "this call gives 2"},
		{"accept with no criterion number", `{"todo_id":"t","accept":{"evidence":[{"criterion":0,"proof":"x"}]}}`, "accept.evidence[0]"},
		{"accept with a blank proof", `{"todo_id":"t","accept":{"evidence":[{"criterion":1,"proof":"  "}]}}`, "accept.evidence[0]"},
		{"rework with only blank gaps", `{"todo_id":"t","rework":{"gaps":[" ",""]}}`, "rework.gaps"},
		{"wait with nothing", `{"todo_id":"t","wait":{}}`, "wait.for (what or whom it waits for); wait.until"},
		{"close with an unknown outcome", `{"todo_id":"t","close":{"outcome":"done","why":"x"}}`, "close.outcome (cannot or unwanted)"},
		{"close with no why", `{"todo_id":"t","close":{"outcome":"unwanted"}}`, "close.why"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if _, err := ReadVerdict(json.RawMessage(tc.in)); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %v, want one with %q", err, tc.want)
			}
		})
	}
}

// An accept with no proofs reads (a to-do without criteria needs none); the to-do's criteria decide once it is read. A
// plan's close sends no card; an acceptance, a decision and the end of what cannot be done do.
func TestAcceptWithoutProofsAndWhatReachesTheOwner(t *testing.T) {
	t.Parallel()
	for _, in := range []string{`{"todo_id":"t","accept":{}}`, `{"todo_id":"t","accept":{"evidence":[]}}`} {
		if v, err := ReadVerdict(json.RawMessage(in)); err != nil || v.Accept == nil || len(v.Accept.Evidence) != 0 {
			t.Fatalf("%s: %+v %v", in, v, err)
		}
	}
	for in, want := range map[string]bool{
		`{"todo_id":"t","accept":{}}`:                                 true,
		`{"todo_id":"t","close":{"outcome":"cannot","why":"x"}}`:      true,
		`{"todo_id":"t","close":{"outcome":"unwanted","why":"x"}}`:    false,
		`{"todo_id":"plan_t","close":{"outcome":"cannot","why":"x"}}`: false,
		`{"todo_id":"t","rework":{"gaps":["a"]}}`:                     false,
		`{"todo_id":"t","wait":{"for":"a","until":"1d"}}`:             false,
	} {
		v, err := ReadVerdict(json.RawMessage(in))
		if err != nil || v.ReachesOwner() != want {
			t.Errorf("%s: ReachesOwner %v, want %v (%v)", in, v.ReachesOwner(), want, err)
		}
	}
}

func TestReworkNoteIsTheGapOrTheirList(t *testing.T) {
	t.Parallel()
	if got := (Rework{Gaps: []string{"the screenshots are missing"}}).Note(); got != "the screenshots are missing" {
		t.Fatalf("one gap: %q", got)
	}
	if got := (Rework{Gaps: []string{"a", "b"}}).Note(); got != "- a\n- b" {
		t.Fatalf("two gaps: %q", got)
	}
}

// verification names a criterion by number like accept.evidence, or by its exact text; a probe may leave verified_at
// and ttl to the hub. The to-do's criteria resolve the names once it is read (criteria.Verify).
func TestReadVerdictTakesVerificationByCriterionNumber(t *testing.T) {
	t.Parallel()
	v, err := ReadVerdict(json.RawMessage(`{"todo_id":"t","accept":{},"verification":[{"criterion":2,"subject_fingerprint":"sha:1",` +
		`"policy":"fresh_required","result":"pass","proof":"HTTP 200"},{"criterion_id":"Build passes","subject_fingerprint":"sha:1"}]}`))
	if err != nil || len(v.Verification) != 2 || v.Verification[0].Criterion != 2 || v.Verification[0].CriterionID != "" ||
		!v.Verification[0].VerifiedAt.IsZero() || v.Verification[0].TTL != 0 || v.Verification[1].Criterion != 0 || v.Verification[1].CriterionID != "Build passes" {
		t.Fatalf("verification: %+v, %v", v.Verification, err)
	}
}

// task_review offers neither wait.watch nor a probe's verified_at: an older caller that sends one is still read.
func TestReadVerdictStillReadsFieldsNoLongerOffered(t *testing.T) {
	t.Parallel()
	v, err := ReadVerdict(json.RawMessage(`{"todo_id":"t","wait":{"in":"1h","watch":"watch_1"}}`))
	if err != nil || v.Wait == nil || v.Wait.Watch != "watch_1" {
		t.Fatalf("wait.watch: %+v, %v", v.Wait, err)
	}
	v, err = ReadVerdict(json.RawMessage(`{"todo_id":"t","verification":[{"criterion":1,"subject_fingerprint":"sha:1","verified_at":"2026-01-02T03:04:05Z"}]}`))
	if err != nil || len(v.Verification) != 1 || v.Verification[0].VerifiedAt.IsZero() {
		t.Fatalf("verified_at: %+v, %v", v.Verification, err)
	}
}

// A wait's gate is the Agent's own words, each on one line; naming a label, who holds it, a link or a watch puts the
// wait outside the task's Agents, a summary alone is what a check looks for, and an older caller's on or source still
// counts as outside (its source is the gate's link).
func TestWaitGateIsTheAgentsWords(t *testing.T) {
	if (Wait{In: "30m", Summary: "Look at the release"}).External() {
		t.Fatal("a summary alone parked the task outside")
	}
	gated := Wait{In: "1d", Label: "  Approval ", Summary: "The database team approves\nthe index", Actor: "Database team",
		Link: "https://example.com/requests/1"}
	g := gated.Gate()
	if !gated.External() || g.Label != "Approval" || g.Summary != "The database team approves the index" ||
		g.Actor != "Database team" || g.Link != "https://example.com/requests/1" || g.Watch != "" {
		t.Fatalf("gate %+v (external %v)", g, gated.External())
	}
	for _, w := range []Wait{{In: "1h", Watch: "watch_1"}, {In: "1h", On: WaitCI}, {In: "1h", Source: "https://example.com/pr/1"}} {
		if !w.External() {
			t.Errorf("%+v is no outside wait", w)
		}
	}
	if g := (Wait{Source: "https://example.com/pr/1"}).Gate(); g.Link != "https://example.com/pr/1" {
		t.Fatalf("a legacy source is no link: %+v", g)
	}
}

// A model that fills every property sends blank branches beside the one it means: those are dropped, but never when two
// branches say something or when none does.
func TestReadVerdictDropsBlankStubBranches(t *testing.T) {
	t.Parallel()
	const stubs = `"rework":{"gaps":[],"member":""},"wait":{"in":" ","after":[""]},"close":{"outcome":"","why":""}`
	for in, want := range map[string]string{
		`{"todo_id":"t","accept":{"evidence":[{"criterion":1,"proof":"x"}]},` + stubs + `}`:                         "accept",
		`{"todo_id":"t","accept":{},"rework":{"gaps":["a"]},"wait":{},"close":{}}`:                                  "rework",
		`{"todo_id":"t","accept":{"evidence":[],"also_done":[""]},"wait":{"for":"CI","until":"1d"},"close":{}}`:     "wait",
		`{"todo_id":"t","accept":{"evidence":[{"criterion":0,"proof":""}]},"close":{"outcome":"cannot","why":"x"}}`: "close",
		`{"todo_id":"t","accept":{},"rework":{},"verification":[{"criterion":1,"subject_fingerprint":"sha:1"}]}`:    "accept",
		`{"todo_id":"t","accept":{}}`: "accept",
		// What GPT sent: a close whose outcome, an enum, is filled and whose why is not.
		`{"todo_id":"t","accept":{"evidence":[{"criterion":1,"proof":"p"}],"also_done":[]},"rework":{"gaps":[""],"member":""},"wait":{"actor":"","after":[],"in":"","label":"","link":"","summary":"","watch":""},"close":{"outcome":"cannot","why":""},"verification":[]}`: "accept",
	} {
		v, err := ReadVerdict(json.RawMessage(in))
		if err != nil {
			t.Errorf("%s: %v", in, err)
			continue
		}
		got := map[string]bool{"accept": v.Accept != nil, "rework": v.Rework != nil, "wait": v.Wait != nil, "close": v.Close != nil}
		for verb, given := range got {
			if given != (verb == want) {
				t.Errorf("%s: %+v, want only %s", in, got, want)
				break
			}
		}
	}
	for in, want := range map[string]string{
		`{"todo_id":"t","accept":{"evidence":[{"criterion":1,"proof":"x"}]},"rework":{"gaps":["a"]}}`: "this call gives 2",
		`{"todo_id":"t","accept":{},"rework":{},"wait":{},"close":{}}`:                                "this call gives 4",
		`{"todo_id":"t","rework":{"member":"s2"},"wait":{"in":"1h"}}`:                                 "this call gives 2",
		`{"todo_id":"t","rework":{"member":"s2"},"close":{}}`:                                         "rework.gaps",
		`{"todo_id":"t","rework":{"gaps":["a"]},"close":{"why":"no"}}`:                                "this call gives 2",
		`{"todo_id":"t","rework":{},"wait":{}}`:                                                       "this call gives 2",
	} {
		if _, err := ReadVerdict(json.RawMessage(in)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", in, err, want)
		}
	}
}

func TestRoomWaitIsAnExternalGate(t *testing.T) {
	t.Parallel()
	v, err := ReadVerdict(json.RawMessage(`{"todo_id":"t","wait":{"in":"1h","room_id":"room_x"}}`))
	if err != nil || !v.Wait.External() || !v.Wait.Gate().Named() {
		t.Fatalf("room gate: %+v %v", v.Wait, err)
	}
	for _, args := range []string{
		`{"todo_id":"t","wait":{"in":"1h","room_id":"room_x","after":["todo_x"]}}`,
		`{"todo_id":"t","accept":{"also_done":["extra"]},"wait":{"room_id":"room_x"}}`,
	} {
		if _, err := ReadVerdict(json.RawMessage(args)); err == nil {
			t.Errorf("accepted ambiguous review %s", args)
		}
	}
}
