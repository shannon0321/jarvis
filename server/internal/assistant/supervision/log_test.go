package supervision

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/todorecord"
)

// The shared ledgers (AGENTS/fixtures/supervision-log.md) come out as the verdicts they pin.
func TestReadLogAnswersTheSharedCases(t *testing.T) {
	path := filepath.Join("..", "..", "..", "..", "spec", "fixtures", "supervision-log", "cases.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Version int `json:"version"`
		Cases   []struct {
			Name        string                     `json:"name"`
			Description string                     `json:"description"`
			Source      string                     `json:"source"`
			Input       json.RawMessage            `json:"input"`
			Expected    map[string]json.RawMessage `json:"expected"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil || len(doc.Cases) == 0 {
		t.Fatalf("%s: %v", path, err)
	}
	for i, c := range doc.Cases {
		var in struct {
			State      string          `json:"state"`
			DoneWhen   []string        `json:"done_when"`
			Agents     []string        `json:"agents"`
			Reviews    []TaskReview    `json:"reviews"`
			Runs       []Run           `json:"runs"`
			Escalation json.RawMessage `json:"escalation"`
		}
		if err := json.Unmarshal(c.Input, &in); err != nil {
			t.Fatalf("%s: %v", c.Name, err)
		}
		got, err := json.Marshal(ReadLog(LogInput{State: in.State, DoneWhen: in.DoneWhen, Reviews: in.Reviews, Runs: in.Runs,
			Escalation: todorecord.ReadEscalation(in.Escalation), Agent: func(ref string) bool { return slices.Contains(in.Agents, ref) }}))
		if err != nil {
			t.Fatal(err)
		}
		if os.Getenv("UPDATE_GOLDEN") != "" {
			doc.Cases[i].Expected["supervision"] = got
			continue
		}
		var have, want any
		if json.Unmarshal(got, &have) != nil || json.Unmarshal(c.Expected["supervision"], &want) != nil {
			t.Fatalf("%s: unreadable", c.Name)
		}
		a, _ := json.Marshal(have)
		b, _ := json.Marshal(want)
		if string(a) != string(b) {
			t.Errorf("%s:\n got  %s\n want %s", c.Name, a, b)
		}
	}
	if os.Getenv("UPDATE_GOLDEN") != "" {
		var out bytes.Buffer
		enc := json.NewEncoder(&out)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		if err := errors.Join(enc.Encode(doc), os.WriteFile(path, out.Bytes(), 0o644)); err != nil {
			t.Fatal(err)
		}
	}
}

// What a look said is for the owner alone: whoever schedules by the runs reads the same with it as without.
func TestALookIsNothingToWhoSchedulesByTheRuns(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	runs := runsOf(start, noEffects(NoEffectCap)...)
	said := slices.Clone(runs)
	for i := range said {
		said[i].Look = &todorecord.Look{Says: "It goes on", Until: start.Add(time.Hour)}
	}
	since, stopped := Breaker{Runs: runs, Now: start.Add(time.Hour)}.Stopped()
	if at, open := (Breaker{Runs: said, Now: start.Add(time.Hour)}).Stopped(); !stopped || open != stopped || !at.Equal(since) {
		t.Errorf("the breaker says %v %v, without looks %v %v", at, open, since, stopped)
	}
	if got := TrailingNoEffect(said); got != TrailingNoEffect(runs) {
		t.Errorf("%d runs without effect, want %d", got, TrailingNoEffect(runs))
	}
}

var logAt = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

// A look stands beside what else its turn did, and takes no words from it: a question is what was asked, a rework what is missing
// (its review can be gone: 20 are kept, and 50 runs), a park a wait. A nudge without an answer says what the look did.
func TestALookTakesNoWordsFromWhatItsTurnDid(t *testing.T) {
	t.Parallel()
	look := &todorecord.Look{Says: "It goes on", Until: logAt.Add(time.Hour)}
	for _, c := range []struct {
		did        RunSummary
		kind, says string
	}{
		{RunSummary{Action: EffectQuestion, Detail: "Which export is right?"}, assistantwire.TodoVerdictKindEscalated, "Which export is right?"},
		{RunSummary{Action: "rework", Detail: "The zone is missing"}, assistantwire.TodoVerdictKindRework, "The zone is missing"},
		{RunSummary{Action: EffectScheduledCheck, Detail: "The change is approved"}, assistantwire.TodoVerdictKindWaiting, "The change is approved"},
		{RunSummary{Action: EffectScheduledCheck, Detail: "It goes on", To: "box/work"}, assistantwire.TodoVerdictKindSteer, "It goes on"},
		{RunSummary{Action: EffectWorkerMessage, To: "box/work"}, assistantwire.TodoVerdictKindSteer, "It goes on"},
		{RunSummary{Action: EffectWorkerMessage, To: "box/work", Detail: "Keep CSV"}, assistantwire.TodoVerdictKindSteer, "Keep CSV"},
		{RunSummary{Action: NoEffect}, assistantwire.TodoVerdictKindHeartbeat, "It goes on"},
	} {
		log := ReadLog(LogInput{Runs: []Run{{At: logAt, DurationMs: 30000, Actor: "server/conv1", Summary: c.did, Look: look}}}).Log
		if len(log) != 1 || log[0].Kind != c.kind || log[0].Says != c.says {
			t.Errorf("%s: %+v", c.did.Action, log)
		}
	}
}

func TestAnswersStandAloneAndSurviveAReviewInTheSameRun(t *testing.T) {
	t.Parallel()
	run := Run{At: logAt, Actor: "box/lead", DurationMs: 10000, Signals: []string{"check_due"}}
	answers := []WorkerAnswer{
		Answer("box/lead", "box/a", "First", logAt.Add(-time.Second)),
		Answer("box/lead", "box/b", "Second", logAt.Add(time.Second)),
		Answer("box/lead", "box/a", strings.Repeat("界", 500), logAt.Add(2*time.Second)),
	}
	review := TaskReview{At: logAt.Add(3 * time.Second), Reviewer: run.Actor, Verdict: "accepted"}
	log := ReadLog(LogInput{Runs: []Run{run}, Answers: answers, Reviews: []TaskReview{review}}).Log
	if len(log) != 4 || !log[0].Final || log[1].Says != strings.Repeat("界", logLine)+"…" ||
		log[2].Says != "Second" || log[2].To.SessionID != "b" || log[3].Says != "First" ||
		!slices.Equal(log[1].Signals, []string{"worker_input", "check_due"}) || !slices.Equal(log[3].Signals, []string{"worker_input"}) {
		t.Fatalf("log = %+v", log)
	}
}

// What stands is of the state the task is in now. Once it was accepted, an older gap was met, though the task was opened again
// as one that had been sent back; and nobody waits for a task its owner closed.
func TestWhatIsOverDoesNotStand(t *testing.T) {
	t.Parallel()
	review := func(minute int, verdict string) TaskReview {
		return TaskReview{At: logAt.Add(time.Duration(minute) * time.Minute), Verdict: verdict, Reviewer: "conv1", Note: "note", Round: 1}
	}
	look := []Run{{At: logAt, DurationMs: 5, Actor: "server/conv1", Summary: RunSummary{Action: NoEffect}, Look: &todorecord.Look{Says: "It goes on", Until: logAt.Add(time.Hour)}}}
	for _, c := range []struct {
		name string
		in   LogInput
		want string
	}{
		{"sent back", LogInput{State: "rework", Reviews: []TaskReview{review(0, "accepted"), review(1, "rework")}}, assistantwire.TodoVerdictKindRework},
		{"opened again", LogInput{State: "rework", Reviews: []TaskReview{review(0, "rework"), review(1, "accepted")}}, ""},
		{"asked for more after the closeout", LogInput{State: "rework", Reviews: []TaskReview{review(0, "rework"), review(1, MainCloseout)}}, ""},
		{"a state of a newer build", LogInput{State: "sleeping", Reviews: []TaskReview{review(0, "rework")}}, ""},
		{"looked at while it goes on", LogInput{Runs: look}, assistantwire.TodoVerdictKindHeartbeat},
		{"looked at, and closed by its owner", LogInput{Runs: look, Closed: true}, ""},
	} {
		got := ""
		if v := ReadLog(c.in).Verdict; v != nil {
			got = v.Kind
		}
		if got != c.want {
			t.Errorf("%s: %q stands, want %q", c.name, got, c.want)
		}
	}
}

// The latest look is on the ledger too, for one that was taken in no run of the task: the log has it once.
func TestALookOutsideARunIsInTheLogOnce(t *testing.T) {
	t.Parallel()
	looked := &Looked{At: logAt.Add(time.Second), By: "box/lead", Look: todorecord.Look{Says: "It goes on", Until: logAt.Add(time.Hour)}}
	agent := func(ref string) bool { return ref == "box/lead" }
	run := Run{At: logAt, DurationMs: 30000, Actor: "box/lead", Summary: RunSummary{Action: NoEffect}}
	ran := run
	ran.Look = &looked.Look
	for _, c := range []struct {
		name string
		in   LogInput
		want int
	}{
		{"no run", LogInput{Looked: looked, Agent: agent}, 1},
		{"a run that took it", LogInput{Looked: looked, Agent: agent, Runs: []Run{ran}}, 1},
		{"a run of another task's", LogInput{Looked: looked, Agent: agent, Runs: []Run{run}}, 2},
		{"a park, which has its review", LogInput{Looked: looked, Agent: agent, Reviews: []TaskReview{{At: looked.At, Verdict: "parked", Reviewer: "box/lead", Reason: "It goes on"}}}, 1},
	} {
		if log := ReadLog(c.in).Log; len(log) != c.want || log[0].Says != "It goes on" || log[0].By.Run == nil {
			t.Errorf("%s: %+v", c.name, log)
		}
	}
}

// Two supervisors on one computer can begin within the same list. Each turn is its own, with what its supervisor said.
func TestTwoSupervisorsAtOneTimeAreTwoRuns(t *testing.T) {
	t.Parallel()
	of := func(actor, says string) Run {
		return Run{At: logAt, Actor: actor, Summary: RunSummary{Action: NoEffect}, Look: &todorecord.Look{Says: says}}
	}
	runs := KeepRun(KeepRun(KeepRun(nil, of("server/conv1", "")), of("box/lead", "The Agent's")), of("server/conv1", "Main's"))
	if len(runs) != 2 || runs[0].Look.Says != "Main's" || runs[1].Look.Says != "The Agent's" {
		t.Fatalf("runs = %+v", runs)
	}
}
