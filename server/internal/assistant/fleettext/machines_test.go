package fleettext

import (
	"strings"
	"testing"
)

func TestFormatMachineFactsSummaryAndCompactStatusTodos(t *testing.T) {
	t.Parallel()
	rows := []MachineFacts{
		{
			ID:                   "box",
			Name:                 "Dev Box",
			State:                "online",
			Cores:                Known(16),
			Load:                 Known(1.25),
			MemoryAvailableBytes: Known(int64(24) * 1024 * 1024 * 1024),
			WorkingAgents:        Known(3),
			Launchers:            Known([]string{"claude", "codex"}),
			FailingLaunchers:     Known([]string{"broken"}),
		},
		{
			ID:          "mac",
			Name:        "mac",
			State:       "offline",
			StateReason: Known(map[string]string{"category": "timeout", "detail": "timed out"}),
		},
	}
	got := FormatMachineFactsSummary(rows, false, 1, func(v any) []string {
		list, _ := v.([]string)
		return list
	})
	for _, want := range []string{
		"- box (Dev Box) [online] · cores=16 · load=1.25 · mem=24.0GiB · working=3 · launchers=claude,codex · failing=broken",
		"- mac [offline: timeout]",
		"(incomplete list; 1 excluded)",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("summary missing %q:\n%s", want, got)
		}
	}
	for _, unwanted := range []string{"model_profile", "tiers", "sample_not_reported"} {
		if strings.Contains(got, unwanted) {
			t.Errorf("summary leaked %q:\n%s", unwanted, got)
		}
	}

	rawTodos := "2 to-do(s), times in UTC:\n" +
		"- todo_1 \"Fix bug\" [open, task] · 1 agent(s) on it\n" +
		"  notes: very long notes snippet that wastes context bytes\n" +
		"- todo_2 \"Review PR\" [open]\n" +
		"  notes: another verbose notes preview\n"
	compact := CompactStatusTodos(rawTodos)
	if strings.Contains(compact, "notes:") || strings.Contains(compact, "wastes context") {
		t.Fatalf("CompactStatusTodos retained notes:\n%s", compact)
	}
	if !strings.Contains(compact, "todo_1") || !strings.Contains(compact, "todo_2") {
		t.Fatalf("CompactStatusTodos dropped todo rows:\n%s", compact)
	}
}
