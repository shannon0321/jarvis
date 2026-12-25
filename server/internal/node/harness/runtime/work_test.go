package runtime

import (
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestBuiltinLocalRuntimeKeepsOutputFileAndMonitorWorkflowKinds(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	valid := func(id string) bool { return id != "" }
	makeSession := func() proto.Session {
		s := proto.Session{
			SessionID: "sess-1",
			Status:    proto.StatusWorking,
			Background: []proto.BackgroundTask{
				{ID: "sh-1", Kind: proto.TaskKindShell, Command: "tail -f app.log", OutputFile: "/var/tmp/sh-1.output", StartedAt: now},
				{ID: "mon-1", Kind: proto.TaskKindMonitor, Description: "Watch CI", OutputFile: "/var/tmp/mon-1.output", StartedAt: now},
				{ID: "wf-1", Kind: proto.TaskKindWorkflow, Description: "Audit", OutputFile: "/var/tmp/wf-1.output", StartedAt: now},
				{ID: "ag-1", Kind: proto.TaskKindAgent, Description: "Helper", OutputFile: "/var/tmp/ag-1.output", StartedAt: now},
				{ID: "unk-1", Kind: "custom", Command: "sleep 10", OutputFile: "/var/tmp/unk-1.output", StartedAt: now},
			},
		}
		ended := now.Add(time.Minute)
		s.SetBackgroundEnded([]proto.BackgroundTask{
			{ID: "mon-done", Kind: proto.TaskKindMonitor, OutputFile: "/var/tmp/mon-done.output", Status: proto.TaskStatusCompleted, StartedAt: now, EndedAt: &ended},
		})
		return s
	}

	t.Run("builtin local claude preserves output files and monitor/workflow kinds", func(t *testing.T) {
		t.Parallel()
		p := Profile{
			Runtime: "claude", Agent: "claude", AgyRuntime: "agy", SubagentSeparator: "@",
			Builtin: true, Daemon: false,
			ValidID: valid, ValidPane: valid, AgyStopped: func(string) bool { return false },
			Now: func() time.Time { return now },
		}
		rows, _ := p.Normalize([]proto.Session{makeSession()})
		if len(rows) != 1 {
			t.Fatalf("rows = %d, want 1", len(rows))
		}
		got := rows[0]
		if len(got.Background) != 5 {
			t.Fatalf("background = %+v", got.Background)
		}
		wantKinds := []string{proto.TaskKindShell, proto.TaskKindMonitor, proto.TaskKindWorkflow, proto.TaskKindAgent, proto.TaskKindShell}
		wantFiles := []string{"/var/tmp/sh-1.output", "/var/tmp/mon-1.output", "/var/tmp/wf-1.output", "/var/tmp/ag-1.output", "/var/tmp/unk-1.output"}
		for i := range wantKinds {
			if got.Background[i].Kind != wantKinds[i] || got.Background[i].OutputFile != wantFiles[i] {
				t.Fatalf("background[%d] = kind:%q file:%q, want kind:%q file:%q",
					i, got.Background[i].Kind, got.Background[i].OutputFile, wantKinds[i], wantFiles[i])
			}
		}
		ended := got.BackgroundEnded()
		if len(ended) != 1 || ended[0].Kind != proto.TaskKindMonitor || ended[0].OutputFile != "/var/tmp/mon-done.output" {
			t.Fatalf("ended = %+v", ended)
		}
	})

	t.Run("external runtime strips output files and normalizes monitor/workflow", func(t *testing.T) {
		t.Parallel()
		p := Profile{
			Runtime: "external", Agent: "external", AgyRuntime: "agy", SubagentSeparator: "@",
			Builtin: false, Daemon: false,
			ValidID: valid, ValidPane: valid, AgyStopped: func(string) bool { return false },
			Now: func() time.Time { return now },
		}
		rows, _ := p.Normalize([]proto.Session{makeSession()})
		got := rows[0]
		for i, task := range got.Background {
			if task.OutputFile != "" {
				t.Fatalf("external background[%d] leaked output file %q", i, task.OutputFile)
			}
			wantKind := proto.TaskKindShell
			if task.ID == "ag-1" {
				wantKind = proto.TaskKindAgent
			}
			if task.Kind != wantKind {
				t.Fatalf("external background[%d] kind = %q, want %q", i, task.Kind, wantKind)
			}
		}
		if ended := got.BackgroundEnded(); len(ended) != 1 || ended[0].OutputFile != "" || ended[0].Kind != proto.TaskKindShell {
			t.Fatalf("external ended = %+v", ended)
		}
	})

	t.Run("daemon runtime strips output files and normalizes monitor/workflow", func(t *testing.T) {
		t.Parallel()
		p := Profile{
			Runtime: "claude", Agent: "claude", AgyRuntime: "agy", SubagentSeparator: "@",
			Builtin: true, Daemon: true,
			ValidID: valid, ValidPane: valid, AgyStopped: func(string) bool { return false },
			Now: func() time.Time { return now },
		}
		rows, _ := p.Normalize([]proto.Session{makeSession()})
		got := rows[0]
		for i, task := range got.Background {
			if task.OutputFile != "" {
				t.Fatalf("daemon background[%d] leaked output file %q", i, task.OutputFile)
			}
			if task.ID == "mon-1" || task.ID == "wf-1" {
				if task.Kind != proto.TaskKindShell {
					t.Fatalf("daemon background[%d] kind = %q, want shell", i, task.Kind)
				}
			}
		}
	})
}
