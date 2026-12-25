package schedule

import (
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/prompts"

	"github.com/shannon0321/jarvis/server/internal/assistant/schedule/schedcron"
)

func TestNextRun(t *testing.T) {
	loc, _ := time.LoadLocation("Asia/Shanghai")
	weekdays := Task{Repeat: RepeatDaily, Time: "09:00", Weekdays: []int{1, 2, 3, 4, 5}, Enabled: true}
	fri := time.Date(2026, 10, 30, 10, 0, 0, 0, loc) // Friday after the run
	if got := NextRun(weekdays, fri, loc); !got.Equal(time.Date(2026, 11, 2, 9, 0, 0, 0, loc)) {
		t.Fatalf("after Friday 10:00 the next weekday run is Monday 09:00, got %v", got)
	}
	before := time.Date(2026, 10, 26, 8, 59, 0, 0, loc)
	if got := NextRun(weekdays, before, loc); !got.Equal(time.Date(2026, 10, 26, 9, 0, 0, 0, loc)) {
		t.Fatalf("same day, got %v", got)
	}
	every := Task{Repeat: RepeatDaily, Time: "21:30"}
	if got := NextRun(every, time.Date(2026, 10, 31, 22, 0, 0, 0, loc), loc); !got.Equal(time.Date(2026, 11, 1, 21, 30, 0, 0, loc)) {
		t.Fatalf("every day, got %v", got)
	}
	if got := NextRun(Task{Time: "9am"}, before, loc); !got.IsZero() {
		t.Fatalf("bad time should never run, got %v", got)
	}
	at := before.Add(time.Hour)
	if got := (Task{Repeat: RepeatInterval, At: at, Enabled: true}).Next(before, loc); !got.Equal(at) {
		t.Fatalf("an interval task's next run is its At, got %v", got)
	}
	if got := (Task{Repeat: RepeatOnce, At: at}).Next(before, loc); !got.IsZero() {
		t.Fatalf("a task that is off has no next run, got %v", got)
	}
}

func TestNextRunAcrossClockChanges(t *testing.T) {
	daily := Task{Repeat: RepeatDaily, Time: "02:30", Enabled: true}
	for _, tc := range []struct {
		name, zone   string
		after, first time.Time
		following    time.Time
	}{
		{name: "spring gap", zone: "America/New_York",
			after: time.Date(2026, 3, 8, 5, 0, 0, 0, time.UTC),
			first: time.Date(2026, 3, 8, 7, 30, 0, 0, time.UTC), following: time.Date(2026, 3, 9, 6, 30, 0, 0, time.UTC)},
		{name: "fall repeated hour", zone: "Europe/Berlin",
			after: time.Date(2026, 10, 24, 22, 0, 0, 0, time.UTC),
			first: time.Date(2026, 10, 25, 0, 30, 0, 0, time.UTC), following: time.Date(2026, 10, 26, 1, 30, 0, 0, time.UTC)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			loc, err := time.LoadLocation(tc.zone)
			if err != nil {
				t.Fatal(err)
			}
			first := NextRun(daily, tc.after, loc)
			if !first.Equal(tc.first) {
				t.Fatalf("first run = %v (%v), want %v", first, first.In(loc), tc.first)
			}
			if following := NextRun(daily, first, loc); !following.Equal(tc.following) {
				t.Fatalf("following run = %v (%v), want %v", following, following.In(loc), tc.following)
			}
		})
	}
}

func TestParseWhen(t *testing.T) {
	loc, _ := time.LoadLocation("Asia/Shanghai")
	now := time.Date(2026, 10, 26, 16, 0, 0, 0, loc)
	cases := map[string]time.Time{
		"30m":                       now.Add(30 * time.Minute),
		"2h":                        now.Add(2 * time.Hour),
		"1d":                        now.Add(24 * time.Hour),
		"2026-10-27T09:50:00+08:00": time.Date(2026, 10, 27, 9, 50, 0, 0, loc),
		"2026-10-27 09:50":          time.Date(2026, 10, 27, 9, 50, 0, 0, loc),
	}
	for in, want := range cases {
		got, err := schedcron.ParseWhen(in, now, loc)
		if err != nil || !got.Equal(want) {
			t.Fatalf("%q: got %v, %v; want %v", in, got, err, want)
		}
	}
	if _, err := schedcron.ParseWhen("tomorrow", now, loc); err == nil {
		t.Fatal("expected an error")
	}
}

func TestRelativeRejectsOverflow(t *testing.T) {
	cases := map[string]bool{
		"213504d":      false,
		"106752d":      false, // the first day count past the largest duration
		"99999999999d": false,
		"-1d":          false,
		"106751d":      true,
		"1d":           true,
		"30m":          true,
	}
	for in, want := range cases {
		if d, ok := schedcron.Relative(in); ok != want || (ok && d <= 0) {
			t.Errorf("schedcron.Relative(%q) = %v, %v; want ok %v", in, d, ok, want)
		}
	}
	if _, err := schedcron.ParseWhen("213504d", time.Now(), time.UTC); err == nil {
		t.Error("at=213504d is refused, not scheduled about 25 minutes from now")
	}
}

func TestUpgradeDefaultRoutines(t *testing.T) {
	formerM, formerE := FormerMorningRoutines(), FormerEveningRoutines()
	edited := formerM[0] + "\n另外提醒我喝水。"
	tasks := []Task{
		{ID: "morning", Repeat: RepeatDaily, Prompt: formerM[len(formerM)-1]},
		{ID: "evening", Repeat: RepeatDaily, Prompt: formerE[len(formerE)-1]},
		{ID: "rt_mine", Repeat: RepeatDaily, Prompt: formerM[1]},
	}
	if !upgradeDefaultRoutines(tasks) {
		t.Fatal("nothing upgraded")
	}
	if tasks[0].Prompt != prompts.RenderMorningRoutine() || tasks[1].Prompt != prompts.RenderEveningRoutine() {
		t.Fatalf("the defaults are current: %q / %q", tasks[0].Prompt, tasks[1].Prompt)
	}
	if tasks[2].Prompt != formerM[1] {
		t.Fatal("another task holding the old text is not the default one: left alone")
	}
	if upgradeDefaultRoutines(tasks) {
		t.Fatal("current prompts are not upgraded again")
	}
	mine := []Task{{ID: "morning", Repeat: RepeatDaily, Prompt: edited}, {ID: "evening", Repeat: RepeatDaily, Prompt: formerE[0] + " "}}
	if upgradeDefaultRoutines(mine) || mine[0].Prompt != edited {
		t.Fatalf("an edited prompt is never touched: %q", mine[0].Prompt)
	}
}

func TestStripScheduleHeaderPreservesLegacyTaskIdentity(t *testing.T) {
	const body = "巡检"
	for _, brand := range []string{"Persona", "Persona"} {
		prompt := "⏰ 巡检（定时任务，每 30 分钟）\n（" + brand + " 会按时再运行它，不用再用 schedule_followup 安排下一次。）\n\n" + body
		if got := StripScheduleHeader(prompt); got != body {
			t.Fatalf("%s task header remained: %q", brand, got)
		}
		if !SameText(prompt, body) {
			t.Fatalf("%s task no longer matches its saved prompt", brand)
		}
		mixed := "（Persona 会按时再运行它。）\n（Persona 会按时再运行它。）\n\n" + prompt
		if got := StripScheduleHeader(mixed); got != body {
			t.Fatalf("mixed task headers remained: %q", got)
		}
	}
}
