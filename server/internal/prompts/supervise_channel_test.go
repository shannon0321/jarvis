package prompts

import (
	"strings"
	"testing"
)

func TestTasksFailingOnOneChannelWithOneCodeReadAsOneChannelFault(t *testing.T) {
	quota := &SuperviseChannelFault{Launcher: "gateway", Model: "m-x", Code: "403_quota"}
	out := RenderSupervise(Supervise{Entries: []SuperviseEntry{
		{ID: "todo_a", Title: "A", Kind: "worker_fault", FaultKind: "turn_error", Channel: quota},
		{ID: "todo_b", Title: "B", Kind: "worker_fault", FaultKind: "turn_error", Channel: quota},
		{ID: "todo_c", Title: "C", Kind: "worker_fault", FaultKind: "turn_error", Channel: &SuperviseChannelFault{Launcher: "other", Code: "400_restricted"}},
	}})
	if strings.Count(out, "Channel fault:") != 1 || !strings.Contains(out, "2 tasks failed on launcher gateway, model m-x with 403_quota (todo_a, todo_b)") {
		t.Fatalf("%s", out)
	}
	if one := RenderSupervise(Supervise{Entries: []SuperviseEntry{{ID: "todo_a", Kind: "worker_fault", Channel: quota}}}); strings.Contains(one, "Channel fault") {
		t.Fatalf("one task is no channel fault: %s", one)
	}
}
