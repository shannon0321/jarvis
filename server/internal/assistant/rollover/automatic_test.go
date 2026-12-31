package rollover

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func TestFreshWindowPrecedesNativeCheckpoints(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		agent, launcher                 string
		window, declared, compact, want int
	}{
		{"agy", "custom", 1048576, 900000, 0, 700000},
		{"agy", "agy", 1048576, 900001, 0, 700000},
		{"agy", "agy", 1048576, 0, 900000, 700000},
		{"agy", "agy", 1048576, 0, 0, 700000},
		{"agy", "agy", 1048576, 800000, 0, 700000},
		{"agy", "agy", 512000, 900000, 0, 412000},
		{"agy", "agy", 1048576, 900000, 500000, 400000},
		{"", "agy", 0, 900000, 0, 700000},
		{"", "agy", 0, 0, 0, 150000},
		{"agy", "agy", 1048576, 256000, 0, 192000},
		{"agy", "agy", 1048576, 900000, 200000, 150000},
		{"codex", "agy", 1048576, 900000, 0, 700000},
		{"codex", "codex", 512000, 800000, 0, 412000},
		{"codex", "codex", 200000, 800000, 0, 150000},
		{"claude", "claude", 1000000, 800000, 0, 700000},
		{"claude", "claude", 1000000, 600000, 0, 500000},
	} {
		row := proto.Session{Status: proto.StatusIdle, Agent: tc.agent, Launcher: tc.launcher, ContextWindow: int32(tc.window), Facets: &proto.SessionFacets{ContextTelemetry: &proto.ContextTelemetry{CompactThresholdTokens: int64(tc.compact)}}}
		for _, used := range []int{tc.want - 1, tc.want} {
			row.ContextTokens = int32(used)
			target := SessionTargetFromProto("box", "main", row, tc.declared)
			host := &fakeHost{hasMain: true, main: target}
			d := New(Dependencies{Host: host})
			out := d.OnTurnEnded(t.Context(), "box", "main")
			if out.Auto != (used == tc.want) || out.Failed {
				t.Errorf("%+v at %d: automatic=%v, failed=%v", tc, used, out.Auto, out.Failed)
			}
		}
	}
}

// The share of its context a conversation is told, and the owner sees, is a share of the point where it goes on in a
// fresh segment: the reported percentage reaches 100 at the switching point.
func TestAContextIsMeasuredAgainstWhereItRollsOver(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name                          string
		used, window, declared, turns int
		percent                       int
		metric                        string
	}{
		{"half of the way", 350_000, 1_048_576, 900_000, 9, 50, "350000/700000 tokens"},
		{"one token short", 699_999, 1_048_576, 900_000, 9, 99, "699999/700000 tokens"},
		{"at the line", 700_000, 1_048_576, 900_000, 9, 100, "700000/700000 tokens"},
		{"a long turn past the line", 745_026, 1_048_576, 900_000, 9, 100, "745026/700000 tokens"},
		{"a smaller window", 140_000, 200_000, 0, 9, 93, "140000/150000 tokens"},
		{"no window reported", 75_000, 0, 0, 9, 50, "75000/150000 tokens"},
		{"no tokens reported", 0, 200_000, 0, 29, 96, "29/30 turns"},
		{"as many turns as a full context", 0, 200_000, 0, 30, 100, "30/30 turns"},
		{"nothing said yet", 0, 200_000, 0, 0, 0, ""},
	} {
		got := EstimateUsage(SessionTarget{ContextTokens: tc.used, ContextWindow: tc.window, MainCompactWindow: tc.declared}, tc.turns)
		if got.Percent != tc.percent || got.Metric != tc.metric || got.Full() != (tc.percent == 100) {
			t.Errorf("%s: %+v (full %v), want %d%% of %q", tc.name, got, got.Full(), tc.percent, tc.metric)
		}
	}
}

func TestAutomaticRolloverAt700kWithConfirmedNativeLimit(t *testing.T) {
	t.Parallel()
	const window, declared = 1_048_576, 900_000
	for _, tc := range []struct {
		used   int64
		reason string
	}{
		{699_999, ""},
		{700_000, "automatic rollover at 100% (700000/700000 tokens)"},
		{745_026, "automatic rollover at 100% (745026/700000 tokens)"},
	} {
		row := proto.Session{SessionID: "main", Status: proto.StatusIdle}
		harness.StartContextGeneration(&row, "thread", "generation", nil)
		if !harness.ObserveContext(&row, harness.ContextPositionOf(row), proto.NativeObservation{
			Basis: contextpolicy.BasisTotal, UsedTokens: proto.Int64(tc.used),
			UsableWindowTokens: window, AutoCompactAtTokens: declared, AutoCompactEnabled: proto.Bool(true),
		}) {
			t.Fatal("native context sample was rejected")
		}
		target := SessionTargetFromProto("box", "main", row, declared)
		if !target.ConfirmedLimit {
			t.Fatal("native compaction threshold was not confirmed")
		}
		h := &writingHost{fakeHost: &fakeHost{hasMain: true, main: target}}
		d := New(Dependencies{Host: h})
		d.OnTurnEnded(t.Context(), "box", "main")
		p := d.State().Pending
		if tc.reason == "" {
			if p != nil || len(h.asked) != 0 {
				t.Fatalf("at %d tokens: requested a brief early, pending %+v", tc.used, p)
			}
		} else if p == nil || len(h.asked) != 1 || p.ContextPercent != 100 || p.Reason != tc.reason {
			t.Fatalf("at %d tokens: wanted %q, got pending %+v", tc.used, tc.reason, p)
		}
	}
}

type writingHost struct {
	*fakeHost
	asked  []string // the rollovers whose brief was asked for
	refuse error
}

func (h *writingHost) RequestBrief(_ context.Context, target SessionTarget, id string) error {
	h.asked = append(h.asked, id)
	return h.refuse
}

func TestFreshHandoffAsksOnceAndCarriesTheBrief(t *testing.T) {
	t.Parallel()
	h := &writingHost{fakeHost: &fakeHost{hasMain: true, main: SessionTarget{MachineID: "box", SessionID: "main", ContextWindow: 200000, ContextTokens: 150000, Status: proto.StatusIdle}}}
	d := New(Dependencies{Host: h})
	d.OnTurnEnded(t.Context(), "box", "main")
	d.OnTurnEnded(t.Context(), "box", "main")
	if len(h.asked) != 1 || len(h.checkpoints) != 0 {
		t.Fatalf("expected one closing turn before the checkpoint is read, got %d requests and %d checkpoints", len(h.asked), len(h.checkpoints))
	}
	reply, err := d.HandleTool(t.Context(), "box", "main", []byte(`{"notes":"Preserve the diagnostic plan.","active_tasks_summary":"Continue the migration."}`))
	if err != nil {
		t.Fatal(err)
	}
	if want := `Handoff received. Reply with a single short confirmation line (for example "Handoff saved.") and end this turn now.`; reply != want {
		t.Fatalf("automatic acknowledgement = %q, want %q", reply, want)
	}
	out := d.OnTurnEnded(t.Context(), "box", "main")
	if !out.Auto || !out.Executed || out.Failed || len(h.cutovers) != 1 || len(h.checkpoints) != 1 {
		t.Fatalf("cutover: %+v", out)
	}
	if got := h.checkpoints[0]; got.ID != h.asked[0] || got.ContextPercent != 100 || got.Brief.Notes != "Preserve the diagnostic plan." || got.Brief.ActiveTasksSummary != "Continue the migration." {
		t.Fatalf("checkpoint asked for: %+v", got)
	}
}

func TestFreshHandoffTimeoutOrRefusalUsesCheckpoint(t *testing.T) {
	t.Parallel()
	for _, refused := range []bool{true, false} {
		synctest.Test(t, func(t *testing.T) {
			h := &writingHost{fakeHost: &fakeHost{hasMain: true, main: SessionTarget{MachineID: "box", SessionID: "main", ContextWindow: 200000, ContextTokens: 160000, Status: proto.StatusIdle}}}
			if refused {
				h.refuse = errors.New("request refused")
			}
			d := New(Dependencies{Host: h})
			d.OnTurnEnded(t.Context(), "box", "main")
			if !refused {
				h.mu.Lock()
				switched := len(h.cutovers) != 0
				h.mu.Unlock()
				if switched {
					t.Fatal("switched before timeout")
				}
				<-time.After(91 * time.Second)
				synctest.Wait()
			}
			if len(h.asked) != 1 || len(h.cutovers) != 1 || !h.checkpoints[0].Brief.Empty() {
				t.Fatalf("refused=%v prompts=%d switches=%d", refused, len(h.asked), len(h.cutovers))
			}
		})
	}
}

// The owner's answer begins a turn in the second an automatic handover is due. The list still calls the conversation idle,
// but the brief is refused as busy. The turn runs to its end where it began, with its tools, and nothing is asked of it
// meanwhile. Then the handover is due as before, with a brief, whether the end is told or only the list shows it.
func TestAHandoverWaitsForTheTurnThatRefusedItsBrief(t *testing.T) {
	t.Parallel()
	for _, told := range []bool{true, false} {
		synctest.Test(t, func(t *testing.T) {
			full := SessionTarget{MachineID: "box", SessionID: "main", ContextWindow: 200000, ContextTokens: 150000, Status: proto.StatusIdle}
			h := &writingHost{fakeHost: &fakeHost{hasMain: true, main: full}, refuse: &rpc.Error{Code: assistantwire.CodeConversationBusy}}
			d := New(Dependencies{Host: h})
			listed := func(status string) {
				d.ObserveUsage(t.Context(), "box", "main", []proto.Session{{SessionID: "main", Status: status, ContextWindow: 200000, ContextTokens: 150000}}, 200000)
				synctest.Wait()
			}
			d.OnTurnEnded(t.Context(), "box", "main")
			listed(proto.StatusIdle)
			listed(proto.StatusIdle)
			h.main.Status = proto.StatusWorking
			listed(proto.StatusWorking)
			<-time.After(5 * time.Minute)
			synctest.Wait()
			if len(h.asked) != 1 || len(h.checkpoints) != 0 || len(h.cutovers) != 0 || d.State().Pending != nil {
				t.Fatalf("during the turn: %d requests, %d checkpoints, %d switches", len(h.asked), len(h.checkpoints), len(h.cutovers))
			}

			h.refuse, h.main.Status = nil, proto.StatusIdle
			if told {
				d.OnTurnEnded(t.Context(), "box", "main")
			} else {
				listed(proto.StatusIdle)
			}
			if len(h.asked) != 2 || h.asked[0] == h.asked[1] || len(h.cutovers) != 0 {
				t.Fatalf("after the turn: asked %q, %d switches", h.asked, len(h.cutovers))
			}
			if _, err := d.HandleTool(t.Context(), "box", "main", []byte(`{"notes":"The answer is acted on."}`)); err != nil {
				t.Fatal(err)
			}
			if out := d.OnTurnEnded(t.Context(), "box", "main"); !out.Executed || out.Failed || len(h.cutovers) != 1 || h.checkpoints[0].Brief.Notes != "The answer is acted on." {
				t.Fatalf("the handover: %+v, checkpoints %+v", out, h.checkpoints)
			}
		})
	}
}

// Writing a brief over a full context takes a minute or more, and longer when the first one is refused: a turn still at
// it when the wait runs out is not interrupted, and what it writes is what the next segment gets.
func TestALateBriefIsTakenUntilTheSwitchBegins(t *testing.T) {
	t.Parallel()
	for name, late := range map[string][]string{"never written": nil, "written late": {"late"}, "written again": {"first", "corrected"}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				h := &writingHost{fakeHost: &fakeHost{hasMain: true, main: SessionTarget{MachineID: "box", SessionID: "main", ContextWindow: 200000, ContextTokens: 151000, Status: proto.StatusDone}}}
				d := New(Dependencies{Host: h})
				d.OnTurnEnded(t.Context(), "box", "main")
				h.mu.Lock()
				h.main.Status = proto.StatusWorking
				h.mu.Unlock()
				<-time.After(91 * time.Second)
				synctest.Wait()
				want := ""
				for _, want = range late {
					if _, err := d.HandleTool(t.Context(), "box", "main", []byte(`{"notes":"`+want+`"}`)); err != nil {
						t.Fatalf("a brief written before the switch was refused: %v", err)
					}
				}
				if len(h.cutovers) > 0 {
					t.Fatal("busy agent interrupted")
				}
				h.main.Status = proto.StatusIdle
				h.main.ContextTokens = 1
				d.ObserveUsage(t.Context(), "box", "main", []proto.Session{{SessionID: "main", Status: proto.StatusIdle}}, 200000)
				synctest.Wait()
				if len(h.cutovers) != 1 || h.checkpoints[0].Brief.Notes != want {
					t.Fatalf("%d switches, checkpoints %+v, want one with the brief %q", len(h.cutovers), h.checkpoints, want)
				}
				if _, err := d.HandleTool(t.Context(), "box", "main", []byte(`{"notes":"after the switch"}`)); err == nil {
					t.Fatal("a segment that ended still wrote a brief")
				}
			})
		})
	}
}

func TestFreshHandoffNeverOvertakesOwnerOrSurvivesAnEpochChange(t *testing.T) {
	t.Parallel()
	h := &writingHost{fakeHost: &fakeHost{hasMain: true, main: SessionTarget{MachineID: "box", SessionID: "main", ContextWindow: 200000, ContextTokens: 150000, Status: proto.StatusIdle, Busy: true, Epoch: 1}}}
	d := New(Dependencies{Host: h})
	d.OnTurnEnded(t.Context(), "box", "main")
	if len(h.asked) != 0 {
		t.Fatal("sent during interactive work")
	}
	h.main.Busy = false
	d.OnTurnEnded(t.Context(), "box", "main")
	if _, err := d.HandleTool(t.Context(), "box", "main", []byte(`{"notes":"outdated"}`)); err != nil {
		t.Fatal(err)
	}
	h.main.Epoch++
	h.main.ContextTokens = 500
	d.OnTurnEnded(t.Context(), "box", "main")
	if len(h.cutovers) != 0 || d.State().Pending != nil {
		t.Fatal("old brief crossed an epoch")
	}
	h.main.ContextTokens = 160000
	h.refuse = errors.New("unavailable")
	d.OnTurnEnded(t.Context(), "box", "main")
	if len(h.asked) != 2 || len(h.cutovers) != 1 || !h.checkpoints[0].Brief.Empty() {
		t.Fatal("new epoch inherited old cooldown or brief")
	}
}

func TestFreshUsageCrossingSurvivesANativeResetBeforeIdle(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		row := proto.Session{SessionID: "main", Agent: "agy", Status: proto.StatusWorking, ContextTokens: 699999, ContextWindow: 1048576}
		h := &writingHost{fakeHost: &fakeHost{hasMain: true, main: SessionTargetFromProto("box", "main", row, 900000)}}
		d := New(Dependencies{Host: h})
		d.ObserveUsage(t.Context(), "box", "main", []proto.Session{row}, 900000)
		synctest.Wait()
		h.main.Status, h.main.ContextTokens = proto.StatusIdle, 5000
		d.OnTurnEnded(t.Context(), "box", "main")
		if len(h.asked) != 0 {
			t.Fatal("latched a crossing before 700000 tokens")
		}
		row.ContextTokens = 700000
		h.main = SessionTargetFromProto("box", "main", row, 900000)
		h.main.ContextTokens = 5000 // the inventory has advanced before notification delivery
		d.ObserveUsage(t.Context(), "box", "main", []proto.Session{row}, 900000)
		synctest.Wait()
		if len(h.asked) != 0 {
			t.Fatal("interrupted a working turn")
		}
		h.main.ContextTokens = 5000
		h.main.Status = proto.StatusIdle
		d.OnTurnEnded(t.Context(), "box", "main")
		if len(h.asked) != 1 {
			t.Fatal("forgot threshold crossing after native reset")
		}
		<-time.After(91 * time.Second)
		synctest.Wait()
		if len(h.cutovers) != 1 {
			t.Fatal("missing checkpoint after native reset")
		}
	})
}

func TestNativeContextReplayAcrossCheckpointsAndRollover(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		row := proto.Session{SessionID: "main", Status: proto.StatusWorking}
		harness.StartContextGeneration(&row, "thread", "generation", nil)
		if report := contextpolicy.Project(row); report.State != contextpolicy.AwaitingConfirmation || report.LimitTokens != 0 {
			t.Fatalf("unconfirmed projection = %+v", report)
		}
		replay := func(used int64) {
			t.Helper()
			sample := proto.NativeObservation{UsedTokens: proto.Int64(used), Basis: contextpolicy.BasisTotal,
				UsableWindowTokens: 950000, AutoCompactAtTokens: 367000, AutoCompactEnabled: proto.Bool(true)}
			if !harness.ObserveContext(&row, harness.ContextPositionOf(row), sample) {
				t.Fatal("current sample was rejected")
			}
			wire, err := json.Marshal(row)
			if err != nil {
				t.Fatal(err)
			}
			row = proto.Session{}
			if err := json.Unmarshal(wire, &row); err != nil {
				t.Fatal(err)
			}
		}
		replay(128450)
		report := contextpolicy.Project(row)
		if report.State != contextpolicy.Effective || *report.UsedTokens*100/report.LimitTokens != 35 {
			t.Fatalf("expected 35%% of the native trigger: %+v", report)
		}
		target := SessionTargetFromProto("box", "main", row, 400000)
		if target.FullAt() != 275250 {
			t.Fatalf("Main threshold = %d", target.FullAt())
		}
		h := &writingHost{fakeHost: &fakeHost{hasMain: true, main: target}}
		d := New(Dependencies{Host: h})
		for cycle := 1; cycle <= 2; cycle++ {
			replay(275250)
			before := harness.ContextPositionOf(row)
			if !harness.ObserveContext(&row, before, proto.NativeObservation{CompactBoundary: &proto.ContextBoundary{Source: "fixture"}}) {
				t.Fatal("compaction missing")
			}
			if harness.ObserveContext(&row, before, proto.NativeObservation{UsedTokens: proto.Int64(367001)}) {
				t.Fatal("accepted a pre-compaction sample")
			}
			if o := contextpolicy.Native(row); o.Cycle != cycle || o.UsedTokens != nil {
				t.Fatalf("compaction state = %+v", o)
			}
			replay(128450)
			if reading := contextpolicy.Project(row); *reading.UsedTokens*100/reading.LimitTokens != 35 {
				t.Fatalf("first fresh sample after compaction = %+v", reading)
			}
			// The Manager first sees each cycle after the native inventory has coalesced the crossing.
			h.main = SessionTargetFromProto("box", "main", row, 400000)
			d.ObserveUsage(t.Context(), "box", "main", []proto.Session{row}, 400000)
		}
		row.Status = proto.StatusIdle
		h.main = SessionTargetFromProto("box", "main", row, 400000)
		d.OnTurnEnded(t.Context(), "box", "main")
		if len(h.asked) != 1 {
			t.Fatal("Main lost the crossing when native context reset")
		}
		<-time.After(91 * time.Second)
		synctest.Wait()
		if len(h.cutovers) != 1 {
			t.Fatalf("cutovers = %d", len(h.cutovers))
		}
	})
}

func TestNativeContextReplayUnconfirmedTriggerKeepsMainRollover(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		row := proto.Session{SessionID: "main", Status: proto.StatusWorking, ContextTokens: 300000, ContextWindow: 200000}
		harness.StartContextGeneration(&row, "thread", "generation", nil)
		harness.ObserveContext(&row, harness.ContextPositionOf(row), proto.NativeObservation{
			Basis: contextpolicy.BasisNativeUsage, UsableWindowTokens: 512000, UsedTokens: proto.Int64(300000),
		})
		target := SessionTargetFromProto("box", "main", row, 400000)
		usage := EstimateUsage(target, 0)
		if target.ConfirmedLimit || usage.Metric != "300000/300000 tokens" || !usage.Full() {
			t.Fatalf("unconfirmed rollover = %+v, usage = %+v", target, usage)
		}
		h := &writingHost{fakeHost: &fakeHost{hasMain: true, main: target}}
		d := New(Dependencies{Host: h})
		d.ObserveUsage(t.Context(), "box", "main", []proto.Session{row}, 400000)
		harness.ObserveContext(&row, harness.ContextPositionOf(row), proto.NativeObservation{
			CompactBoundary: &proto.ContextBoundary{Source: "fixture"},
		})
		row.Status = proto.StatusIdle
		h.main = SessionTargetFromProto("box", "main", row, 400000)
		if got := EstimateUsage(h.main, 0); got.Metric != "" || h.main.FullAt() != 300000 {
			t.Fatalf("checkpoint projected stale usage: target = %+v, usage = %+v", h.main, got)
		}
		d.OnTurnEnded(t.Context(), "box", "main")
		if len(h.asked) != 1 {
			t.Fatal("Main did not request its brief at the compatible threshold")
		}
		<-time.After(91 * time.Second)
		synctest.Wait()
		if len(h.cutovers) != 1 {
			t.Fatalf("cutovers = %d", len(h.cutovers))
		}
	})
}

func TestNativeRolloverUsesLegacyReadingsOnlyForLegacyPeers(t *testing.T) {
	t.Parallel()
	const declared = 800000
	row := proto.Session{SessionID: "main", ContextTokens: 200000, ContextWindow: 240000}
	if target := SessionTargetFromProto("box", "main", row, declared); target.FullAt() != 180000 || !EstimateUsage(target, 0).Full() {
		t.Fatalf("legacy rollover = %+v", target)
	}
	binding := &proto.LaunchBinding{Fingerprint: "current"}
	harness.StartContextGeneration(&row, "thread", "next-generation", binding)
	checkPending := func(stage string) {
		t.Helper()
		target := SessionTargetFromProto("box", "main", row, declared)
		if target.ContextTokens != 0 || target.ContextWindow != 0 || target.FullAt() != 700000 || EstimateUsage(target, 0).Full() {
			t.Errorf("%s borrowed legacy usage: %+v", stage, target)
		}
	}
	checkPending("new generation")
	harness.ObserveContext(&row, harness.ContextPositionOf(row), proto.NativeObservation{
		Basis: contextpolicy.BasisTotal, UsedTokens: proto.Int64(200000),
	})
	if target := SessionTargetFromProto("box", "main", row, declared); target.ContextTokens != 200000 || target.ContextWindow != 0 || target.FullAt() != 700000 {
		t.Errorf("native count without a window = %+v", target)
	}
	row.Facets.ContextBinding = &proto.LaunchBinding{Fingerprint: "other"}
	checkPending("binding mismatch")
}

func TestRolloverDoesNotReplayDeliveredDecisionsAsOwnerMessages(t *testing.T) {
	t.Parallel()
	text := prompts.RenderDecisionAnswered(prompts.DecisionAnswered{ID: "odc_example", Question: "Ready?", Answer: "Yes"})
	items := []proto.Item{
		{Seq: 2, ID: "a", Role: "user", Kind: proto.KindText, Text: text},
		{Seq: 3, ID: "b", Role: "user", Kind: proto.KindText, Text: text, ClientMsgID: "segment-once:dcr_odc_example_1"},
		{Seq: 4, ID: "c", Role: "user", Kind: proto.KindText, Text: "Keep this", ClientMsgID: "owner"},
	}
	window := ExtractWindowMessages(items, Watermark{LastSeq: 1})
	if len(window) != 1 || window[0].ID != "c" {
		t.Errorf("replayed %d messages", len(window))
	}
}

func TestACrossingBelongsToItsSegment(t *testing.T) {
	t.Parallel()
	h := &writingHost{fakeHost: &fakeHost{hasMain: true, main: SessionTarget{MachineID: "box", SessionID: "main", Agent: "agy", ContextWindow: 1048576, MainCompactWindow: 900000, ContextTokens: 809861, Status: proto.StatusWorking, Epoch: 1}}}
	d := New(Dependencies{Host: h})
	d.ObserveUsage(t.Context(), "box", "main", []proto.Session{{SessionID: "main", Agent: "agy", ContextWindow: 1048576, ContextTokens: 809861, Status: proto.StatusWorking}}, 900000)
	h.main.Epoch++
	h.main.Status = proto.StatusIdle
	h.main.ContextTokens = 1000
	d.OnTurnEnded(t.Context(), "box", "main")
	if len(h.asked) != 0 {
		t.Fatal("old crossing survived a segment change")
	}
	h.main.ContextTokens = 809861
	d.OnTurnEnded(t.Context(), "box", "main")
	if len(h.asked) != 1 {
		t.Fatal("missed the new segment's own crossing")
	}
}

func (m *memSeedStore) CompareSetting(_ context.Context, key string, revision int64, value any) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var prev attempt
	if raw := m.data[key]; raw != nil {
		if err := json.Unmarshal(raw, &prev); err != nil {
			return false, err
		}
	}
	if prev.Revision != revision {
		return false, nil
	}
	next, err := json.Marshal(value)
	if err == nil {
		m.data[key] = next
	}
	return err == nil, err
}

func TestBriefSurvivesManagerReplacementAndBusyTurnWithoutAnotherPrompt(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := &writingHost{fakeHost: &fakeHost{hasMain: true, main: SessionTarget{
			MachineID: "box", SessionID: "main", Epoch: 8, ContextWindow: 1048576, MainCompactWindow: 900000,
			NativeIdentity: contextpolicy.NativeIdentity{Thread: "thread", Generation: "before"}, ContextTokens: 700000, Status: proto.StatusIdle,
		}}}
		deps := Dependencies{Host: h, Store: newMemSeedStore()}
		d := New(deps)
		d.OnTurnEnded(t.Context(), "box", "main")
		if len(h.asked) != 1 {
			t.Fatalf("requests = %v", h.asked)
		}
		id := h.asked[0]
		d.briefTimer.Stop() // predecessor exits while the model is writing
		h.main.Status = proto.StatusWorking
		h.main.NativeIdentity.Generation = "after"
		d = New(deps)
		d.OnTurnEnded(t.Context(), "box", "main")
		ack, err := d.RequestRollover(t.Context(), "box", "main", Request{HandoffBrief: HandoffBrief{Notes: "Verify the rollout."}})
		if err != nil || !ack.Auto || ack.RolloverID != id {
			t.Fatalf("automatic brief became a second request: %+v, %v", ack, err)
		}
		d = New(deps)
		h.main.Status, h.main.Busy = proto.StatusIdle, true
		h.main.ContextTokens = 1000
		d.OnTurnEnded(t.Context(), "box", "main")
		if len(h.checkpoints) != 0 || d.HandingOver("main") {
			t.Error("overtook a queued message or kept its hold")
		}
		h.main.Busy = false
		h.cutoverErr = &rpc.Error{Code: assistantwire.CodeConversationBusy}
		if out := d.OnTurnEnded(t.Context(), "box", "main"); out.Executed || d.State().Pending == nil {
			t.Fatalf("lost brief to a racing admission: %+v", out)
		}
		var saved map[string]any
		if _, err := deps.Store.Setting(t.Context(), attemptKey, &saved); err != nil {
			t.Fatal(err)
		}
		if _, duplicate := saved["Deferred"]; duplicate {
			t.Error("saved a separate hold flag alongside retry timing")
		}
		// A predecessor stored this same immediate retry as a flag.
		delete(saved, "RetryAt")
		saved["Deferred"] = true
		if err := deps.Store.(*memSeedStore).PutSetting(t.Context(), attemptKey, saved); err != nil {
			t.Fatal(err)
		}
		d = New(deps)
		if d.HandingOver("main") {
			t.Error("restarting restored the hold of a deferred switch")
		}
		h.cutoverErr = nil
		idle := proto.Session{SessionID: "main", Status: proto.StatusIdle}
		harness.StartContextGeneration(&idle, "thread", "after", nil)
		d.ObserveUsage(t.Context(), "box", "main", []proto.Session{idle}, 900000)
		synctest.Wait()
		if len(h.asked) != 1 || len(h.events) != 1 || h.events[0].RolloverID != id || len(h.checkpoints) != 2 ||
			h.checkpoints[1].Brief.Notes != "Verify the rollout." || h.cutovers[1].NativeIdentity.Generation != "after" {
			t.Fatalf("requests=%v, events=%v, checkpoints=%+v", h.asked, h.events, h.checkpoints)
		}
	})
}

func TestRejectedPreparationStopsAutomaticRequestsForTheSourceSegment(t *testing.T) {
	t.Parallel()
	clk := newFakeClock()
	h := &writingHost{fakeHost: &fakeHost{hasMain: true, main: SessionTarget{
		MachineID: "box", SessionID: "main", Epoch: 7, ContextWindow: 200000, ContextTokens: 160000, Status: proto.StatusIdle,
	}}}
	deps := Dependencies{Host: h, Clock: clk, Store: newMemSeedStore()}
	d := New(deps)
	d.OnTurnEnded(t.Context(), "box", "main")
	if _, err := d.HandleTool(t.Context(), "box", "main", []byte(`{"notes":"Keep this brief."}`)); err != nil {
		t.Fatal(err)
	}
	h.cutoverErr = errors.New("preparation refused")
	for range 9 {
		d.OnTurnEnded(t.Context(), "box", "main")
		clk.Advance(cooldown)
		d = New(deps)
	}
	if len(h.asked) != 1 || len(h.cutovers) != 2 || h.checkpoints[1].Brief.Notes != "Keep this brief." || d.State().Pending != nil {
		t.Fatalf("requests=%v, attempts=%d, pending=%+v", h.asked, len(h.cutovers), d.State().Pending)
	}
	h.main.Epoch++
	d.OnTurnEnded(t.Context(), "box", "main")
	if len(h.asked) != 2 || h.asked[0] == h.asked[1] {
		t.Fatalf("a fresh segment needs its own request: %v", h.asked)
	}
}

func TestPendingQuestionDefersTheBriefAndOnlyDefiniteRefusalRearmsIt(t *testing.T) {
	t.Parallel()
	refusal := &rpc.Error{Code: proto.CodeInteractionPending, Data: json.RawMessage(`{"delivered":"none"}`)}
	h := &writingHost{fakeHost: &fakeHost{hasMain: true, main: SessionTarget{
		MachineID: "box", SessionID: "main", ContextTokens: 160000, Status: proto.StatusIdle,
	}}, refuse: refusal}
	deps := Dependencies{Store: newMemSeedStore(), Host: h}
	d := New(deps)
	d.OnTurnEnded(t.Context(), "box", "main")
	if d.State().Pending != nil || len(h.checkpoints) != 0 {
		t.Fatal("racing interaction caused a switch")
	}
	refusal.Data = json.RawMessage(`{"delivered":"unknown"}`)
	if busy(refusal) {
		t.Fatal("an uncertain send must not release its reservation")
	}
	h.refuse = nil
	d = New(deps)
	d.OnTurnEnded(t.Context(), "box", "main")
	if len(h.asked) != 2 || d.State().Pending == nil {
		t.Fatal("a definite refusal consumed the request")
	}
}
