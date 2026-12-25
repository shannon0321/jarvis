package assistant

import (
	"context"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/schedule/briefing"

	"github.com/shannon0321/jarvis/server/internal/assistant/schedule"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/prompts"
)

// briefReportStart keeps a Report's ordinary model input unchanged (north-star lines only), while retaining the full
// fixed snapshot for a possible model-failure fallback. briefSent attaches it without a normal feed item, briefClaim
// and briefPush ignore it on success, so a successful Report has exactly its old card/feed/push behavior.
func (s *Service) briefReportStart(ctx context.Context, t schedule.Task, now time.Time) string {
	facts := s.briefFactsAt(ctx, now, t.ID)
	s.brief.Start(t.ID, facts, t.Label(), true)
	if _, ok := s.store().(northStarStore); !ok {
		return ""
	}
	return prompts.RenderNorthStarFacts(facts.NorthStarLines)
}

// briefFallback is the one notification path for a failed Facts/Report turn. Retry failures and a new hub on the same
// store see the same routine+due receipt. A later successful retry still uses briefMirror/briefPush normally and does
// not retract this card. false when this manager holds no facts of the run (it restarted since): the failure is then
// told as any other run's.
func (s *Service) briefFallback(ctx context.Context, scheduled schedule.ScheduleRun, t schedule.Task) bool {
	facts := s.brief.ForSession(scheduled.SessionID)
	s.briefFallbackRun(ctx, scheduled, t, Device{ID: scheduled.MachineID, Name: s.machineName(scheduled.MachineID)}, facts)
	return facts != nil
}

// briefFallbackRun delivers one retained snapshot. A started turn finds it by session; a run that failed before its
// conversation started passes the by-task snapshot directly. Both consume the same routine+due receipt.
func (s *Service) briefFallbackRun(ctx context.Context, scheduled schedule.ScheduleRun, t schedule.Task, m Device, run *briefing.Run[*briefFacts]) {
	if !t.Facts && !t.Report {
		return
	}
	if run == nil {
		s.logf("task %s: model failed but its briefing facts are no longer available", t.ID)
		return
	}
	if !s.sched.ClaimBriefFallback(ctx, scheduled) {
		return
	}
	l := run.Facts.l
	header := i18n.T(l, "assistant-briefing.fallback_header")
	id := briefFallbackID(scheduled)
	plain := s.briefPlainWithHeader(run.Facts, run.Label, "", header)

	// The app item has its own deterministic ID, so even a caller retried within this process cannot append it twice.
	body := run.Facts.body(s, run.Label)
	body.Notice = header
	fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	if _, err := s.appendFeedOnce(fctx, "feed_brief_fallback_"+id, scheduled.SessionID, feedBrief, scheduled.RefID, body); err != nil {
		s.logf("briefing fallback feed %s: %v", t.ID, err)
	}
	cancel()

	// deliver preserves this stable notification ID (push/pushResult would replace it with a random one).
	s.coverFinishedPush(scheduled.SessionID)
	s.deliver(Notification{ID: "ntf_brief_fallback_" + id, Kind: assistantwire.NotifyDone, Attention: assistantwire.AttentionFYI, DeviceID: m.ID, Subtitle: m.Name,
		SessionID: scheduled.SessionID, Title: run.Label, Body: plain})
}

// briefNotStarted covers model resolution and conversation-start failures, where no watcher exists. The fixed facts go
// to the task's conversation, or main when this run intended to create one. A Facts/Report retry keeps the original due.
func (s *Service) briefNotStarted(ctx context.Context, t schedule.Task, failed schedule.ScheduleRun) {
	scheduled := failed
	if scheduled.SessionID == "" {
		scheduled.SessionID = t.SessionID
	}
	if scheduled.SessionID == "" {
		scheduled.SessionID = t.RunSessionID
	}
	cfg := s.settings(ctx)
	if scheduled.SessionID == "" {
		scheduled.SessionID = cfg.Main
	}
	machine := scheduled.MachineID
	if machine == "" {
		machine = t.MachineID
	}
	if machine == "" {
		machine = cfg.MachineID
	}
	if m, ok := s.device(ctx, machine); ok {
		scheduled.MachineID = m.ID
		s.briefFallbackRun(ctx, scheduled, t, m, s.brief.ForTask(t.ID))
	} else {
		s.logf("task %s: model failed before a conversation started and no device can deliver its briefing facts", t.ID)
	}
}
