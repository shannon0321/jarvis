package todo

import (
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/todorecord"
)

// A hold counts only while the Agent it belongs to is still assigned, and only from that assignment on.
func TestASnapshotDropsHoldsOfAnEndedAssignment(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	at := func(h int) time.Time { return t0.Add(time.Duration(h) * time.Hour) }
	ended := at(3)
	pause := func(session string, h int) assistantwire.ExecutionPause {
		return assistantwire.ExecutionPause{Machine: "m", Session: session, At: at(h), Count: 9, Limit: 40}
	}
	question := func(from string, h int) *todorecord.Escalation {
		return &todorecord.Escalation{Kind: "question", Text: "Which region?", From: from, At: at(h)}
	}
	lead := TodoAgent{MachineID: "m", SessionID: "lead", Source: SourceLeader, LinkedAt: at(0)}
	worker := TodoAgent{MachineID: "m", SessionID: "w", LinkedAt: at(0)}
	released := func(a TodoAgent) TodoAgent { a.ReleasedAt = &ended; return a }
	relinked := func(a TodoAgent) TodoAgent { a.LinkedAt = ended; return a }
	for _, c := range []struct {
		name     string
		agents   []TodoAgent
		question *todorecord.Escalation
		reopened *time.Time
		asks     bool
		paused   bool
	}{
		{"both still assigned", []TodoAgent{lead, worker}, question("m/lead", 1), nil, true, true},
		{"the paused Agent was replaced", []TodoAgent{lead, released(worker)}, question("m/lead", 1), nil, true, false},
		{"the paused Agent came back later", []TodoAgent{lead, relinked(worker)}, question("m/lead", 1), nil, true, false},
		{"the supervisor left", []TodoAgent{released(lead), worker}, question("m/lead", 1), nil, false, true},
		{"another supervisor took over", []TodoAgent{{MachineID: "m", SessionID: "lead2", Source: SourceLeader, LinkedAt: at(0)}, worker}, question("m/lead", 1), nil, false, true},
		{"both began before the to-do was reopened", []TodoAgent{lead, worker}, question("m/lead", 1), &ended, false, false},
		{"its request's supervisor asks about a part", []TodoAgent{worker}, question("m/lead", 1), nil, true, true},
		{"its request has another supervisor since", []TodoAgent{worker}, question("m/lead0", 1), nil, false, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			v := &Supervision{Supervisor: "m/lead", Escalation: c.question}
			v.Control.SetExecution(pause("w", 1))
			item := Todo{ID: "todo_1", Agents: c.agents, Supervision: v, ReopenedAt: c.reopened}
			got := Snapshot(&item).Supervision
			if (got.Escalation != nil) != c.asks || (len(got.Control.Execution) == 1) != c.paused {
				t.Fatalf("question %v pauses %v", got.Escalation, got.Control.Execution)
			}
			if item.Supervision.Escalation == nil || len(item.Supervision.Control.Execution) != 1 {
				t.Fatal("reading the to-do changed its ledger")
			}
		})
	}
}

// Only work somebody can accept needs an acceptance: a wait alone does not.
func TestNeedsAcceptance(t *testing.T) {
	done, dismissed := time.Now(), time.Now()
	ledger := &Supervision{Supervisor: "conv"}
	for name, c := range map[string]struct {
		t    Todo
		want bool
	}{
		"supervisor without a ledger": {Todo{Agents: []TodoAgent{{Source: SourceLeader, SessionID: "lead"}}}, true},
		"released supervisor":         {Todo{Agents: []TodoAgent{{Source: SourceLeader, SessionID: "lead", ReleasedAt: &done}}}, false},
		"no ledger":                   {Todo{Origin: "conv"}, false},
		"a personal wait":             {Todo{Supervision: ledger}, false},
		"handed out":                  {Todo{Supervision: ledger, Origin: "conv"}, true},
		"planned":                     {Todo{Supervision: ledger, PlanID: "plan"}, true},
		"criteria":                    {Todo{Supervision: &Supervision{DoneWhen: []string{"shipped"}}}, true},
		"an Agent on it":              {Todo{Supervision: ledger, Agents: []TodoAgent{{SessionID: "s"}}}, true},
		"only a dismissed Agent":      {Todo{Supervision: ledger, Agents: []TodoAgent{{SessionID: "s", DismissedAt: &dismissed}}}, false},
		"closed":                      {Todo{Supervision: ledger, Origin: "conv", DoneAt: &done}, false},
	} {
		if got := c.t.NeedsAcceptance(); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}
