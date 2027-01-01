package prompts

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

// told is a supervision message of entries, as each of its two readers gets it.
func told(entries ...SuperviseEntry) map[string]string {
	return map[string]string{"Main": RenderSupervise(Supervise{Entries: entries}), "a supervisor Agent": RenderWorkerSupervise(entries)}
}

func TestSupervisionSharesReviewInstructionsButKeepsEachTasksProof(t *testing.T) {
	t.Parallel()
	const rule = "Reports require independent checks. Recheck missing, conflicting, expired or live evidence."
	notice := SuperviseEntry{ID: "todo_notice", Kind: "accepted"}
	for reader, msg := range told(notice) {
		if strings.Contains(msg, rule) {
			t.Errorf("%s got review instructions without facts", reader)
		}
	}
	stop := func(id string, rev int) SuperviseEntry {
		return SuperviseEntry{ID: id, Kind: "worker_stopped", SpecFromTodo: true,
			Facts: &ReviewFacts{Revision: rev, Lines: []ReviewFact{
				{Number: 1, Text: "Export streams", State: "met", Evidence: id + " passed", Missing: true},
			}}}
	}
	for reader, msg := range told(notice, stop("todo_a", 2), stop("todo_b", 3)) {
		if strings.Count(msg, rule) != 1 || strings.Count(msg, "Needs verification: #1") != 2 ||
			!strings.Contains(msg, "spec_rev=2") || !strings.Contains(msg, "todo_a passed") ||
			!strings.Contains(msg, "spec_rev=3") || !strings.Contains(msg, "todo_b passed") {
			t.Errorf("%s needs one review rule and both proofs:\n%s", reader, msg)
		}
	}
}

// Whoever is told of a stop acts on what the Agent said and on what is recorded of each criterion. Both come with the
// message, so that nobody spends a round on reading what the message was about.
func TestAStopComesWithAllItsAgentSaidAndEveryCriterion(t *testing.T) {
	t.Parallel()
	reply := "CONCLUSION the export job streams now.\n\n" + strings.Repeat("| 步骤 | 结果 | 说明 |\n", 150) + "\ngo test ./internal/export passed\nCLOSING ready for review."
	entry := SuperviseEntry{ID: "todo_export", Title: "Stream the export", Kind: "worker_stopped", Session: "sess-1", Machine: "box", SpecFromTodo: true,
		Last: reply, LastWhole: true, Said: "Done: the export streams.", Evidence: []string{"exit 0 of the export probe", "commit 3f9c2a7b1d"},
		Facts: &ReviewFacts{Lines: []ReviewFact{
			{Number: 1, State: "met", Source: "agent:box/sess-1", Text: "The export streams its rows", Evidence: "exit 0 of the export probe, 40000 rows", Missing: true},
			{Number: 2, State: "pending", Text: "The docs name the new flag", Missing: true},
			{Number: 3, State: "met", Source: "agent:box/sess-1", Text: "Told before", Evidence: "told before", Unchanged: true},
		}}}
	for reader, msg := range told(entry) {
		for _, want := range []string{"(whole):", "CONCLUSION the export job streams now.", "CLOSING ready for review.", "Done: the export streams.", "- commit 3f9c2a7b1d",
			"#1 [met] source=agent:box/sess-1 · The export streams its rows\n      exit 0 of the export probe, 40000 rows",
			"#2 [pending] source=ledger · The docs name the new flag", "Needs verification: #1 #2"} {
			if !strings.Contains(msg, want) {
				t.Errorf("%s's message lacks %q:\n%s", reader, want, msg)
			}
		}
		if n := strings.Count(msg, "| 步骤 | 结果 | 说明 |"); n != 150 {
			t.Errorf("%s got %d of the reply's 150 rows", reader, n)
		}
		for _, unwanted := range []string{"omitted", "agent_read", "todo_get", "- exit 0 of the export probe", "Told before"} {
			if strings.Contains(msg, unwanted) {
				t.Errorf("%s's message sends its reader away or repeats itself: %q", reader, unwanted)
			}
		}
	}
}

// A reply over the room keeps its start and its end around how much is left out, and names the one read that has it all;
// so does one of which only the first words are known, because its computer did not answer.
func TestAReplyInPartNamesTheReadThatHasItAll(t *testing.T) {
	t.Parallel()
	entry := SuperviseEntry{ID: "todo_1", Title: "Task", Kind: "worker_stopped", Session: "sess-1", Machine: "box",
		Last: "构建开始🚀：" + strings.Repeat("编译输出，", 1000) + "根因：端口被占用 exit_code=1", LastWhole: true}
	first := entry
	first.Last, first.LastWhole = "The build is done and…", false
	pointer := map[string]string{"Main": "(a part, agent_read session_id=sess-1 brief=true full=true has all of it):",
		"a supervisor Agent": "(a part, agent_read todo_id=todo_1 session_id=sess-1 brief=true full=true has all of it):"}
	for reader, msg := range told(entry) {
		if !strings.Contains(msg, pointer[reader]) || !strings.Contains(msg, "构建开始🚀") || !strings.Contains(msg, "exit_code=1") || !strings.Contains(msg, " chars] … ") || !utf8.ValidString(msg) {
			t.Errorf("%s: an overlong reply:\n%s", reader, msg)
		}
	}
	for reader, msg := range told(first) {
		if !strings.Contains(msg, pointer[reader]) || !strings.Contains(msg, "The build is done and…") {
			t.Errorf("%s: a reply known in part:\n%s", reader, msg)
		}
	}
}

// The owner is sent to a long reply instead of being told it again. Main gets the place of each one it hears of, whole,
// in part or only checked by a supervisor Agent, and the rule for it once. A supervisor Agent writes to no owner.
func TestMainGetsThePlaceOfEveryLastReply(t *testing.T) {
	t.Parallel()
	const link = "/s/box/sess-1?at=msg-9%230"
	stop := SuperviseEntry{ID: "todo_1", Title: "Design the export", Kind: "worker_stopped", Session: "sess-1", Machine: "box", Last: "Option B.", LastWhole: true, LastLink: link}
	long, first := stop, stop
	long.Last = strings.Repeat("a long design, ", 1000)
	first.LastWhole = false
	said := stop
	said.Said = "Option B. It is ready."
	closeout := SuperviseEntry{ID: "todo_2", Title: "Audit the login", Kind: "ready_for_main_closeout", LastLink: link}
	for _, c := range []struct {
		entry SuperviseEntry
		want  string
	}{
		{stop, "What the Agent said last (whole, " + link + "):\n   Option B."},
		{long, "What the Agent said last (a part, " + link + ", agent_read session_id=sess-1 brief=true full=true has all of it):"},
		{first, "What the Agent said last (a part, " + link + ", agent_read session_id=sess-1 brief=true full=true has all of it):"},
		{said, "Its worker's last reply: " + link},
		{closeout, "Its worker's last reply: " + link},
	} {
		msgs := told(c.entry, SuperviseEntry{ID: "todo_3", Title: "Other", Kind: "worker_stopped", Session: "sess-2", Last: "Two.", LastWhole: true, LastLink: "/s/box/sess-2?at=m"})
		if msg := msgs["Main"]; !strings.Contains(msg, c.want) || strings.Count(msg, "Never tell it again.") != 1 {
			t.Errorf("Main's message lacks %q or the rule:\n%s", c.want, msg)
		}
		if msg := msgs["a supervisor Agent"]; strings.Contains(msg, "?at=") || strings.Contains(msg, "Never tell it again.") {
			t.Errorf("a supervisor Agent is sent to a page:\n%s", msg)
		}
	}
	stop.LastLink = ""
	if msg := told(stop)["Main"]; !strings.Contains(msg, "(whole):") || strings.Contains(msg, "Never tell it again.") {
		t.Errorf("a reply without a place:\n%s", msg)
	}
}

// Many stops in one message share one room, so a busy moment cannot flood its reader, and each still has its end.
func TestTheRepliesOfOneMessageShareItsRoom(t *testing.T) {
	t.Parallel()
	var entries []SuperviseEntry
	for i := range 8 {
		entries = append(entries, SuperviseEntry{ID: fmt.Sprintf("todo_%d", i), Title: "Task", Kind: "worker_stopped", Session: fmt.Sprintf("s%d", i),
			Last: strings.Repeat("line of output\n", 600) + fmt.Sprintf("END_%d", i), LastWhole: true})
	}
	for reader, msg := range told(entries...) {
		if len(msg) > 2*SuperviseRepliesBytes { // 72 KB of replies came in
			t.Errorf("%s got %d bytes for eight stops", reader, len(msg))
		}
		for i := range 8 {
			if !strings.Contains(msg, fmt.Sprintf("END_%d", i)) {
				t.Errorf("%s: stop %d lost its end", reader, i)
			}
		}
	}
}

// What a short reply does not need of the room goes to the long one beside it.
func TestAShortReplyLeavesItsRoomToALongerOne(t *testing.T) {
	t.Parallel()
	entries := []SuperviseEntry{{ID: "todo_long", Title: "Task", Kind: "worker_stopped", Session: "long", Last: strings.Repeat("line of output\n", 350) + "END", LastWhole: true}}
	for i := range 3 {
		entries = append(entries, SuperviseEntry{ID: fmt.Sprintf("todo_%d", i), Title: "Task", Kind: "worker_stopped", Session: fmt.Sprintf("s%d", i), Last: "Done.", LastWhole: true})
	}
	for reader, msg := range told(entries...) {
		if strings.Contains(msg, "omitted") || strings.Count(msg, "line of output") != 350 {
			t.Errorf("%s: a reply of %d bytes was cut beside three of a word", reader, len(entries[0].Last))
		}
	}
}

// A report stands beside a reply that has some of its lines too: without a line they share, such as a heading, the rest
// would say something else. What a cut takes out of the reply is no reason to leave it out of the report or the evidence.
func TestAReportKeepsItsLinesBesideAReplyThatSharesSomeOrLosesThem(t *testing.T) {
	t.Parallel()
	entry := SuperviseEntry{ID: "todo_queue", Title: "Fix the queue", Kind: "worker_stopped", Session: "s1", LastWhole: true,
		Said:     "Not done:\n- The migration of the old rows.\n- The rollback script.",
		Last:     "The queue drains in order: https://git.example.test/acme/app/pull/482\n\nNot done:\n- The dashboard.",
		Evidence: []string{"https://git.example.test/acme/app/pull/482", "commit 3f9c2a7b1d"}}
	for reader, msg := range told(entry) {
		if !strings.Contains(msg, "Not done:\n     - The migration of the old rows.\n     - The rollback script.") || !strings.Contains(msg, "Not done:\n   - The dashboard.") {
			t.Errorf("%s: a report lost its heading:\n%s", reader, msg)
		}
		if strings.Count(msg, "pull/482") != 1 || !strings.Contains(msg, "- commit 3f9c2a7b1d") {
			t.Errorf("%s: evidence the reply has, and evidence it has not:\n%s", reader, msg)
		}
	}
	blocked := "Blocked on: the owner has to approve migration 0042"
	entry.Said = blocked
	entry.Last = strings.Repeat("a line of the log\n", 400) + blocked + "\nhttps://git.example.test/acme/app/pull/482\ncommit 3f9c2a7b1d\n" + strings.Repeat("a line of the log\n", 400)
	for reader, msg := range told(entry) {
		for _, want := range []string{blocked, "- https://git.example.test/acme/app/pull/482", "- commit 3f9c2a7b1d", "omitted"} {
			if !strings.Contains(msg, want) {
				t.Errorf("%s: lost with the middle of the reply: %q", reader, want)
			}
		}
	}
}

func TestClippingKeepsRunesWhole(t *testing.T) {
	t.Parallel()
	text := strings.Repeat("中文é🚀 ab ", 200)
	for limit := range 400 {
		if got := clipHeadTail(text, limit); !utf8.ValidString(got) || limit > 60 && len(got) > limit {
			t.Fatalf("limit %d: %d bytes, valid=%v", limit, len(got), utf8.ValidString(got))
		}
	}
	if clipHeadTail("short", 5) != "short" {
		t.Fatal("a text within the limit was cut")
	}
}
