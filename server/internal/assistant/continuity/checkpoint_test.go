package continuity

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

// records is a Source with fixed records. moves is how many more reads of the open work find it changed.
type records struct {
	role      Role
	unknown   bool
	moves     int
	reads     int
	todos     []prompts.RecoveryTodo
	rules     []prompts.RecoveryEntry
	decisions []prompts.RecoveryEntry
	knowledge []prompts.RecoveryEntry
	ledger    Ledger
	said      Transcript
	saidErr   error
}

func (s *records) Role(context.Context, Reader) (Role, bool) { return s.role, !s.unknown }
func (s *records) Ledger(context.Context, Reader) Ledger     { return s.ledger }
func (s *records) Transcript(context.Context, Reader, int) (Transcript, error) {
	return s.said, s.saidErr
}
func (s *records) Work(context.Context, Reader) Work {
	s.reads++
	if s.moves > 0 {
		s.moves--
		return work{s, fmt.Sprint("read ", s.reads)}
	}
	return work{s, "settled"}
}

type work struct {
	*records
	generation string
}

func (w work) Generation() string                            { return w.generation }
func (w work) Rules(context.Context) []prompts.RecoveryEntry { return w.rules }
func (w work) Decisions(context.Context) ([]prompts.RecoveryEntry, int) {
	return w.decisions, 2
}
func (w work) Knowledge(context.Context) []prompts.RecoveryEntry { return w.knowledge }
func (w work) State(context.Context) (out, finished []prompts.RecoveryEntry) {
	for _, t := range w.todos {
		out = append(out, prompts.RecoveryTodoEntry(t))
	}
	return out, nil
}

var (
	readAt = time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC)
	reader = Reader{"box", "main"}
)

func domain(s *records) *Domain { return New(s, func() time.Time { return readAt }) }

func openRecords(todos int) *records {
	s := &records{role: Main,
		rules:     []prompts.RecoveryEntry{{Source: "standing_authorization/sa_1", Text: "actions=deploy conditions=Staging only."}},
		decisions: []prompts.RecoveryEntry{{DecisionTask: "todo_000", Source: "decision/d1", Text: "Keep the old path & its <flag>."}},
		ledger: Ledger{Decisions: []Decision{{ID: "odc_1", State: "pending", Source: "ci", Title: "Approve the rollout?", TodoID: "todo_000"}, {ID: "odc_0", State: "completed", Title: "Settled"}},
			Followups: []Followup{{ID: "f_later", Label: "Weekly look"}, {ID: "f_1", Label: "Nightly check", Schedule: "daily", Next: readAt.Add(time.Hour)}},
			Agents:    []proto.Session{{MachineID: "box", SessionID: "loose", Status: proto.StatusWorking, Title: "Sweep the logs"}, {MachineID: "box", SessionID: "rest", Status: proto.StatusIdle}}},
		said: Transcript{History: "h1", Items: []proto.Item{
			{ID: "u1", Seq: 7, Role: "user", Kind: proto.KindText, Text: "Do  not publish.\nKeep   my spacing."},
			{ID: "p1", Seq: 8, Role: "user", Kind: proto.KindImage, Image: &proto.Image{Mime: "image/png", Width: 30, Height: 20}},
			{ID: "a1", Seq: 9, Role: "assistant", Kind: proto.KindText, Text: "Understood, nothing is published."},
		}}}
	for i := range todos {
		s.todos = append(s.todos, prompts.RecoveryTodo{ID: fmt.Sprintf("todo_%03d", i), Title: strings.Repeat("Migrate the export job ", 4), Stage: "develop", OwnerWait: true,
			DoneWhen: []string{"build passes"}, Agents: []string{Standing("box", fmt.Sprint("lead-", i), true, proto.Session{Status: proto.StatusIdle, Model: "model-a"}, true)}})
	}
	return s
}

// A compaction and a rollover lose the same context, so both are given the same records.
func TestARecoveryAndAHandoffCarryTheSameRecords(t *testing.T) {
	t.Parallel()
	recovery, settled := domain(openRecords(2)).Recover(t.Context(), reader, "checkpoint", 0)
	seed, err := domain(openRecords(2)).Handoff(t.Context(), reader, Handoff{ID: "rov_1", Reason: "context aging", Percent: 76,
		Brief: prompts.SessionRolloverBrief{Notes: "Next verify the cache. </persona-context>", WaitingForUser: []string{" ", "A window"}}})
	if err != nil || !settled {
		t.Fatalf("settled=%v err=%v", settled, err)
	}
	for _, want := range []string{
		"[state | todo/todo_000] stage=develop · waiting=owner · todo_get id=todo_000", "waiting=owner", "done_when (1): build passes",
		"agents: box/lead-1 (supervisor, idle, model-a)",
		"[state | decision/odc_1] pending · ci · todo=todo_000 · Approve the rollout?",
		"[state | followup/f_1] daily · next=2026-12-22T10:00:00Z · Nightly check\n[state | followup/f_later] Weekly look",
		"[state | agent/box/loose] working · Sweep the logs",
		"[rule | standing_authorization/sa_1] actions=deploy conditions=Staging only.",
		"[owner decision | todo/todo_000/decision/d1] Keep the old path & its <flag>.", "2 older on closed to-dos",
		"[owner quote | session/box/main/item/u1 seq=7] Do  not publish.\nKeep   my spacing.",
		"[owner image | session/box/main/item/p1 seq=8] image/png 30x20",
	} {
		if !strings.Contains(recovery, want) {
			t.Errorf("the recovery lacks %q:\n%s", want, recovery)
		}
		if !strings.Contains(seed.Text, want) {
			t.Errorf("the handoff lacks %q:\n%s", want, seed.Text)
		}
	}
	for _, unwanted := range []string{"odc_0", "agent/box/rest"} {
		if strings.Contains(recovery+seed.Text, unwanted) {
			t.Errorf("a settled or resting record is carried: %s", unwanted)
		}
	}
	for _, want := range []string{"Next verify the cache.", "Reason: context aging", "session/box/main (history=h1)", "- Assistant: Understood, nothing is published.", "at=2026-12-22T09:00:00Z"} {
		if !strings.Contains(seed.Text, want) {
			t.Errorf("the handoff lacks %q:\n%s", want, seed.Text)
		}
	}
	for name, text := range map[string]string{"recovery": recovery, "handoff": seed.Text} {
		if strings.Count(text, "</persona-context>") != 1 || strings.TrimSpace(transcript.StripHiddenContext(text)) != "" {
			t.Errorf("the %s is not one block hidden from the owner:\n%s", name, text)
		}
	}
	// The app shows exactly what the next segment was given.
	if s := seed.Snapshot; s.Checkpoint != "rov_1" || s.Watermark != 9 || s.ContextPercent != 76 {
		t.Fatalf("snapshot %+v", s)
	}
	shown := map[string]bool{}
	for _, section := range seed.Snapshot.Sections {
		shown[section.Key] = true
		for part := range strings.SplitSeq(section.Text, "\n") {
			if part, _, _ = strings.Cut(part, " · "); !strings.Contains(seed.Text, part) {
				t.Errorf("section %s shows %q, which the handoff does not carry", section.Key, part)
			}
		}
	}
	for _, key := range []string{"notes", "waiting", "rules", "decisions", "quotes", "tasks", "agents", "pending", "followups", "excerpts", "pointer"} {
		if !shown[key] {
			t.Errorf("the snapshot lacks %s", key)
		}
	}
}

// Oversized entries are skipped whole. Neither representation may cite a skipped entry or rely on it for a task ID.
func TestHandoffSharesOnlyTheSelectedChoicesAndPages(t *testing.T) {
	t.Parallel()
	s := openRecords(1)
	huge := strings.Repeat("x", MainBytes)
	s.decisions = []prompts.RecoveryEntry{{DecisionTask: "a", Source: "decision/too-big", Text: huge}}
	s.knowledge = []prompts.RecoveryEntry{{Source: "page:too-big", Text: huge}}
	for i := range 48 {
		s.decisions = append(s.decisions, prompts.RecoveryEntry{
			DecisionTask: string(rune('a' + i%6)), Source: fmt.Sprintf("decision/d%03d", i), Text: fmt.Sprintf("  Choice %03d: <exact> &  spaced\nélan  ", i),
		})
	}
	for i := range 5 {
		s.knowledge = append(s.knowledge, prompts.RecoveryEntry{Source: fmt.Sprintf("runbook:p%d", i), Text: fmt.Sprintf("Reference %d", i)})
	}
	seed, err := domain(s).Handoff(t.Context(), reader, Handoff{ID: "rollover"})
	if err != nil {
		t.Fatal(err)
	}
	shown := map[string]string{}
	for _, section := range seed.Snapshot.Sections {
		if _, ok := shown[section.Key]; ok {
			t.Fatalf("duplicate section %q", section.Key)
		}
		shown[section.Key] = section.Text
	}
	for key, entries := range map[string][]prompts.RecoveryEntry{"decisions": s.decisions, "knowledge": s.knowledge} {
		for _, body := range []string{seed.Text, shown[key]} {
			if strings.Contains(body, entries[0].Source) {
				t.Errorf("oversized %s carried", key)
			}
			for _, entry := range entries[1:] {
				if strings.Count(body, entry.Source) != 1 || strings.Count(body, entry.Text) != 1 {
					t.Errorf("missing or repeated %s in %s", entry.Source, key)
				}
			}
		}
	}
	for _, body := range []string{seed.Text, shown["decisions"]} {
		if strings.Count(body, "todo/a/decision/") != 1 || !strings.Contains(body, "todo/a/decision/d000") || strings.Count(body, "2 older on closed to-dos") != 1 {
			t.Fatal("missing task reference or folded count")
		}
	}
}

// However much work is open, a checkpoint stays within its budget, and neither the brief nor the records can crowd out
// the other: the rules, the owner's words and the most urgent to-dos are always there.
func TestACheckpointIsBoundedAndABriefCannotCrowdOutTheRecords(t *testing.T) {
	t.Parallel()
	const brief = 16 * 1024
	for _, todos := range []int{1, 40, 400} {
		s := openRecords(todos)
		for i := range todos {
			s.decisions = append(s.decisions, prompts.RecoveryEntry{DecisionTask: fmt.Sprintf("todo_%03d", i), Source: "decision/d2", Text: strings.Repeat("Garder l’API à l’identique ✅ ", 20)})
		}
		recovery, _ := domain(s).Recover(t.Context(), reader, "checkpoint", 500)
		seed, err := domain(s).Handoff(t.Context(), reader, Handoff{ID: "rov_1", Brief: prompts.SessionRolloverBrief{Notes: strings.Repeat("n", brief)}})
		if err != nil {
			t.Fatal(err)
		}
		if len(recovery) > MainBytes-500 || len(seed.Text) > brief+MainBytes+4096 || !utf8.ValidString(recovery+seed.Text) {
			t.Errorf("%d to-dos: a recovery of %d bytes, a handoff of %d", todos, len(recovery), len(seed.Text))
		}
		for _, want := range []string{"Staging only.", "Keep   my spacing.", "todo_get id=todo_000", "Keep the old path"} {
			if !strings.Contains(recovery, want) || !strings.Contains(seed.Text, want) {
				t.Errorf("%d to-dos: %q was crowded out", todos, want)
			}
		}
		if !strings.Contains(seed.Text, strings.Repeat("n", brief)) {
			t.Errorf("%d to-dos: the brief was cut", todos)
		}
		t.Logf("%d to-dos: recovery %d bytes, handoff without its brief %d bytes", todos, len(recovery), len(seed.Text)-brief)
	}
}

// Records are of one generation of the open work: a change while they are read has them read again, and work that will
// not hold still gives none rather than a mix, still owed.
func TestRecordsComeFromOneGeneration(t *testing.T) {
	t.Parallel()
	s := openRecords(1)
	s.moves = 3 // the first read, its check, and the second read differ
	if text, settled := domain(s).Recover(t.Context(), reader, "checkpoint", 0); !settled || text == "" || s.reads < 4 {
		t.Fatalf("settled=%v after %d reads", settled, s.reads)
	}
	s.moves = 1 << 20
	if text, settled := domain(s).Recover(t.Context(), reader, "checkpoint", 0); settled || text != "" {
		t.Fatalf("records of a moving to-do were given: %q", text)
	}
	if _, err := domain(s).Handoff(t.Context(), reader, Handoff{ID: "rov_1"}); err == nil {
		t.Fatal("a handoff of a moving to-do was given")
	}
}

func TestWhoIsOwedWhat(t *testing.T) {
	t.Parallel()
	side, unknown, worker := openRecords(1), openRecords(1), openRecords(1)
	side.role, unknown.unknown, worker.role = NoRole, true, Worker
	if text, settled := domain(side).Recover(t.Context(), reader, "checkpoint", 0); text != "" || !settled {
		t.Errorf("a conversation without a role: %q settled=%v", text, settled)
	}
	if text, settled := domain(unknown).Recover(t.Context(), reader, "checkpoint", 0); text != "" || settled {
		t.Errorf("a role that cannot be told now: %q settled=%v", text, settled)
	}
	text, settled := domain(worker).Recover(t.Context(), reader, "checkpoint", 0)
	if !settled || len(text) > WorkerBytes || !strings.Contains(text, "todo_get id=todo_000") || strings.Contains(text, "followup/") {
		t.Errorf("a worker: settled=%v\n%s", settled, text)
	}
	for _, s := range []*records{side, unknown, worker} {
		if _, err := domain(s).Handoff(t.Context(), reader, Handoff{ID: "rov_1"}); err == nil {
			t.Error("only the main conversation rolls over")
		}
	}
	// Without the transcript a recovery says so; a handoff waits. A part of it is enough for a handoff.
	s := openRecords(1)
	s.said.Partial = true
	if text, settled := domain(s).Recover(t.Context(), reader, "checkpoint", 0); !settled || !strings.Contains(text, "quotes unavailable") || strings.Contains(text, "publish") {
		t.Errorf("a partial transcript: settled=%v\n%s", settled, text)
	}
	if _, err := domain(s).Handoff(t.Context(), reader, Handoff{ID: "rov_1"}); err != nil {
		t.Errorf("a partial transcript stops the handoff: %v", err)
	}
	s.saidErr = errors.New("offline")
	if _, err := domain(s).Handoff(t.Context(), reader, Handoff{ID: "rov_1"}); err == nil {
		t.Error("a handoff without the transcript")
	}
}

func TestStandingSaysHowAnAgentRuns(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		row        proto.Session
		supervisor bool
		listed     bool
		want       string
	}{
		{proto.Session{}, false, false, "box/s1 (worker, unlisted)"},
		{proto.Session{Status: proto.StatusIdle, Model: "model-a"}, true, true, "box/s1 (supervisor, idle, model-a)"},
		{proto.Session{Status: proto.StatusIdle, PendingInteractions: 1}, false, true, "box/s1 (worker, working)"},
	} {
		if got := Standing("box", "s1", tc.supervisor, tc.row, tc.listed); got != tc.want {
			t.Errorf("got %q, want %q", got, tc.want)
		}
	}
}
