package assistant

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/models"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// sessionLimitLine is Claude Code's line for a session limit that resets in about in (to the minute, in UTC), and that reset.
func sessionLimitLine(in time.Duration) (string, time.Time) {
	reset := time.Now().UTC().Add(in).Truncate(time.Minute)
	return fmt.Sprintf("You've hit your session limit · resets %s (UTC)", reset.Format("3:04pm")), reset
}

const launchersHealthKey = "launchers.health"

func seedHealthRecords(t *testing.T, s *Service, records ...LauncherHealth) {
	t.Helper()
	st := s.store()
	if st == nil {
		st = &memStore{}
	}
	if err := st.PutSetting(t.Context(), launchersHealthKey, map[string][]LauncherHealth{"records": records}); err != nil {
		t.Fatal(err)
	}
	deps := s.modelsDependencies()
	deps.Store = func() models.Store { return st }
	s.catalog = models.New(deps)
}

// editHealth reloads the persisted shape used to arrange historical observations.
func editHealth(t *testing.T, s *Service, machine, launcher string, edit func(*LauncherHealth)) {
	t.Helper()
	records := s.healthRecords(t.Context(), "", "")
	for i := range records {
		if records[i].Machine == machine && records[i].Launcher == launcher {
			edit(&records[i])
			seedHealthRecords(t, s, records...)
			return
		}
	}
	t.Fatalf("no health record for %s on %s", launcher, machine)
}

func checkedCount(f *fakeHub, key string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, k := range f.checked {
		if k == key {
			n++
		}
	}
	return n
}

// A subscription's usage limit is its own class whatever comes before its words; a gateway's 429, rate limit or quota
// keeps the class it had.
func TestLauncherHealthClassifiesUsageLimits(t *testing.T) {
	for text, want := range map[string]string{
		"You've hit your session limit · resets 4:20pm (Asia/Shanghai)":                              errKindUsageLimit,
		"Error: You've hit your weekly limit · resets Sep 28, 4pm (America/New_York)":                errKindUsageLimit,
		"You've hit your limit · resets 9am (UTC)":                                                   errKindUsageLimit,
		"Claude AI usage limit reached|1790000000":                                                   errKindUsageLimit,
		"ERROR: You've hit your usage limit. Upgrade to Pro (<url>) or try again at 3:05 PM.":        errKindUsageLimit,
		`stream error: {"codex_error_info":"usage_limit_exceeded"}`:                                  errKindUsageLimit,
		`turn/completed: {"codexErrorInfo":"usageLimitExceeded"}`:                                    errKindUsageLimit,
		"API Error: Request rejected (429) · quota reached":                                          errKindOther,
		`API Error: 429 {"type":"error","error":{"type":"rate_limit_error","message":"rate limit"}}`: errKindOther,
		`API Error: 403 {"error":"monthly quota exceeded"}`:                                          errKindAuth,
		"You've hit your stride, nice work":                                                          errKindOther,
	} {
		if got := classifyLauncherError(text); got != want {
			t.Errorf("%q: %s, want %s", text, got, want)
		}
	}
}

// Unusable until a known reset, however long ago it was recorded, and no longer after it; one too far off is misread
// and counts as no reset, like a limit whose words name no time zone (Codex's): the usual healthStale.
func TestLauncherHealthUsageLimitUnusableUntilTheReset(t *testing.T) {
	now := time.Now()
	ahead, past, absurd := now.Add(time.Hour), now.Add(-time.Minute), now.Add(9*24*time.Hour)
	limit := func(checked time.Duration, reset *time.Time) LauncherHealth {
		return LauncherHealth{State: healthFailing, Kind: errKindUsageLimit, CheckedAt: now.Add(-checked), ResetsAt: reset}
	}
	for _, c := range []struct {
		name string
		r    LauncherHealth
		want bool
	}{
		{"reset ahead, recorded longer ago than healthStale", limit(7*time.Hour, &ahead), true},
		{"reset past", limit(time.Hour, &past), false},
		{"no reset, recent", limit(time.Hour, nil), true},
		{"no reset, stale", limit(7*time.Hour, nil), false},
		{"absurd reset, recent", limit(time.Hour, &absurd), true},
		{"absurd reset, stale", limit(7*time.Hour, &absurd), false},
	} {
		if got := c.r.Unusable(time.Now()); got != c.want {
			t.Errorf("%s: unusable = %v, want %v", c.name, got, c.want)
		}
	}
	if _, ok := limit(time.Hour, &absurd).LimitReset(); ok {
		t.Error("an absurd reset was read as one")
	}

	// Recorded: the reset off the words when they name a time zone, none when they do not; one handed in too far
	// off is dropped. A limit after a block clears the block: the request got through.
	s, f := launcherHealthHub(t)
	ctx := context.Background()
	postJSON(t, s, "/api/v1/launchers/health/check")
	if r := healthState(s, "l4", "work"); r.State != healthFailing {
		t.Fatalf("l4 failure was not recorded: %+v", r)
	}
	line, reset := sessionLimitLine(2 * time.Hour)
	r := s.recordHealth(ctx, "l4", "work", healthResult{err: "Error: " + line, source: healthSourceCheck})
	if r.State != healthFailing || r.Kind != errKindUsageLimit || r.ResetsAt == nil || !r.ResetsAt.Equal(reset) || r.BlockedReason != "" || !r.Unusable(time.Now()) {
		t.Fatalf("with a reset: %+v", r)
	}
	r = s.recordHealth(ctx, "box", "work", healthResult{err: "You've hit your usage limit. Try again at 3:05 PM.", source: healthSourceCheck})
	if r.Kind != errKindUsageLimit || r.ResetsAt != nil || !r.Unusable(time.Now()) {
		t.Fatalf("without a reset: %+v", r)
	}
	r = s.recordHealth(ctx, "box", "work", healthResult{err: line, source: healthSourceCheck, kind: errKindUsageLimit, resetsAt: &absurd})
	if r.ResetsAt != nil {
		t.Fatalf("an absurd reset kept: %+v", r)
	}
	if r = s.recordHealth(ctx, "l4", "work", healthResult{ok: true, source: healthSourceCheck}); r.State != healthOK || r.Kind != "" || r.ResetsAt != nil {
		t.Fatalf("after a pass: %+v", r)
	}
	if len(f.pushes) != 0 {
		t.Fatalf("pushed: %+v", f.pushes)
	}
}

// Readiness reads a usage-limited launcher as a rate limit that passes by itself, until its reset.
func TestLauncherHealthUsageLimitInReadiness(t *testing.T) {
	_, s, _ := readyMachine(t, proto.Session{SessionID: "m1", State: proto.StateIdle, LastText: "你好，我是 Persona。", UpdatedAt: time.Now().Add(-time.Hour)})
	ctx := context.Background()
	line, reset := sessionLimitLine(time.Hour)
	s.recordHealth(ctx, "server", "claude", healthResult{err: line, source: healthSourceSession, kind: errKindUsageLimit, resetsAt: &reset})
	if m := readinessStep(t, getReadiness(t, s, "", ""), StepModel); m.State != StepProblem || m.Code != proto.TurnErrorRateLimited {
		t.Fatalf("limited: %+v", m)
	}
	editHealth(t, s, "server", "claude", func(r *LauncherHealth) { past := time.Now().Add(-time.Minute); r.ResetsAt = &past })
	if m := readinessStep(t, getReadiness(t, s, "", ""), StepModel); m.State != StepOK {
		t.Fatalf("after the reset: %+v", m)
	}
}

// The records a page reads are the ones that hold now, as machines_list counts them: a launcher whose quota has reset, or
// whose failure is too old to count, was shown as failing for weeks, on every computer it had ever run out on.
func TestTheHealthRecordsLeaveOutWhatNoLongerHolds(t *testing.T) {
	s, _ := launcherHealthHub(t)
	now := time.Now()
	ahead, past := now.Add(time.Hour), now.Add(-time.Minute)
	limit := func(launcher string, checked time.Duration, reset *time.Time) LauncherHealth {
		return LauncherHealth{Machine: "box", Launcher: launcher, State: healthFailing, Kind: errKindUsageLimit, CheckedAt: now.Add(-checked), ResetsAt: reset}
	}
	seedHealthRecords(t, s, limit("reset", 10*time.Hour, &past), limit("no word of a reset", 96*time.Hour, nil), limit("used up", 7*time.Hour, &ahead),
		LauncherHealth{Machine: "box", Launcher: "signed out", State: healthBlocked, Kind: errKindAuth, CheckedAt: now.Add(-time.Hour)},
		LauncherHealth{Machine: "box", Launcher: "works", State: healthOK, CheckedAt: now.Add(-900 * time.Hour)})
	var got []string
	for _, r := range s.healthRecords(t.Context(), "", "box") {
		got = append(got, r.Launcher)
	}
	if want := []string{"signed out", "used up", "works"}; !slices.Equal(got, want) {
		t.Fatalf("records %v, want %v", got, want)
	}
}

// A limit whose words say how long it lasts holds a launcher for that long, not for the hours a failure with no known
// reset does. It is logged and told to the apps although the record on file says failing already: that one is from a
// limit long over, and the launcher has counted as usable since.
func TestAShortQuotaLimitHoldsALauncherForAsLongAsItSays(t *testing.T) {
	const quota = "Individual quota reached. Please upgrade your subscription to increase your limits."
	const lasts = 8*time.Minute + 34*time.Second
	s, f := launcherHealthHubOn(t, newStorelessService)
	synctest.Test(t, func(t *testing.T) {
		ctx := context.Background()
		var logs []string
		s.logf = func(format string, args ...any) { logs = append(logs, fmt.Sprintf(format, args...)) }
		meets := func(words string) {
			f.setSessions("l4", familyLimitTurn("s1", words, time.Now(), nil))
			s.launcherLimitTurnSettled(ctx, "l4", "s1")
		}
		meets(quota)
		time.Sleep(7 * 24 * time.Hour) // sleep-ok: the fake clock of a synctest bubble, no wall time
		if r, bad := s.launcherUnusable(ctx, "l4", "work"); bad || r.State != healthFailing {
			t.Fatalf("a week later: unusable %t, %+v", bad, r)
		}

		logs = nil
		f.mu.Lock()
		f.events = nil
		f.mu.Unlock()
		meets(quota + " Resets in 8m34s.")
		reset := time.Now().Add(lasts)
		if r, bad := s.launcherUnusable(ctx, "l4", "work"); !bad || r.ResetsAt == nil || !r.ResetsAt.Equal(reset) {
			t.Fatalf("at the limit: unusable %t until %v, want until %v", bad, r.ResetsAt, reset)
		}
		if len(logs) != 1 || !strings.Contains(logs[0], "work on l4: ") || !strings.Contains(logs[0], "failing (usage_limit: "+quota) || f.eventTypes() != "launcher_health" {
			t.Fatalf("the new limit was logged as %q and told to the apps as %q", logs, f.eventTypes())
		}
		time.Sleep(lasts - time.Nanosecond) // sleep-ok: the fake clock of a synctest bubble, no wall time
		if _, bad := s.launcherUnusable(ctx, "l4", "work"); !bad {
			t.Fatal("usable before the reset")
		}
		time.Sleep(time.Nanosecond) // sleep-ok: the fake clock of a synctest bubble, no wall time
		if r, bad := s.launcherUnusable(ctx, "l4", "work"); bad {
			t.Fatalf("still off after its reset: %+v", r)
		}
	})
}
