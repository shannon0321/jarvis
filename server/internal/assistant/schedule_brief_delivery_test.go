package assistant

import (
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/schedule"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func TestTaskBriefingModelSnapshotFailureKeepsFixedFacts(t *testing.T) {
	for _, report := range []bool{false, true} {
		name := "facts"
		if report {
			name = "report"
		}
		t.Run(name, func(t *testing.T) {
			f := newFakeHub().withMachine()
			st := newSettingsFaultStore()
			task := schedule.Task{ID: "brief-job", Title: "Briefing", Prompt: "Give me the briefing", Repeat: schedule.RepeatOnce,
				At: time.Now().Add(-time.Minute), MachineID: "server", Facts: !report, Report: report}
			st.failRead = modelRecordKey("task." + task.ID)
			s := newServiceOn(t, f, st)
			initBriefFallbackState(s)
			setSettings(t, s, func(v *Settings) { v.Main = "main" })
			setTasks(s, task)
			s.brief.Start(task.ID, briefFallbackFacts(), "Earlier briefing", false)
			if _, err := s.sched.RunTask(task, task.At, time.Now(), true, false); err == nil || f.sent() != 0 {
				t.Fatalf("model preparation failure sent a turn: %v, sends=%d", err, f.sent())
			}
			waitFor(t, "model preparation fallback notification", func() bool { return len(f.pushed()) == 1 })
			pushes := f.pushed()
			header := i18n.T(i18n.ZhHans, "assistant-briefing.fallback_header")
			if len(pushes) != 1 || pushes[0].Title != task.Label() || !strings.HasPrefix(pushes[0].Body, header+"\n") {
				t.Fatalf("model preparation lost the fixed-facts fallback: pushes=%+v", pushes)
			}
			_, runs := scheduleState(s)
			if len(runs) != 1 || runs[0].Status != schedule.RunFailed || runs[0].DeliveryUnknown {
				t.Fatalf("model preparation lost its pre-delivery failure: %+v", runs)
			}
		})
	}
}

func TestTaskBriefingUnknownDeliveryDoesNotRetryOrFallback(t *testing.T) {
	for _, report := range []bool{false, true} {
		name := "facts"
		if report {
			name = "report"
		}
		t.Run(name, func(t *testing.T) {
			f := newFakeHub().withMachine()
			s := newTestService(t, f)
			initBriefFallbackState(s)
			setSettings(t, s, func(v *Settings) { v.Main = "main" })
			s.runRetry = time.Second
			f.failAssistant = rpc.ErrClosed
			synctest.Test(t, func(t *testing.T) {
				task := schedule.Task{ID: "brief-job", Title: "Briefing", Prompt: "Give me the briefing", Repeat: schedule.RepeatOnce,
					At: time.Now().Add(-time.Minute), MachineID: "server", Facts: !report, Report: report}
				setTasks(s, task)
				if _, err := s.sched.RunTask(task, task.At, time.Now(), false, false); err == nil {
					t.Fatal("lost turn receipt reported success")
				}
				passRetry(s)
				_, runs := scheduleState(s)
				if len(runs) != 1 || !runs[0].DeliveryUnknown || runs[0].Status != schedule.RunFailed {
					t.Fatalf("unknown briefing delivery was retried: %+v", runs)
				}
				if len(f.pushed()) != 1 {
					t.Fatalf("unknown delivery needs one failure notice, no fallback: pushes=%+v", f.pushed())
				}
			})
		})
	}
}
