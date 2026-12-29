package sessioncap

// Level is a position in a decision chain. The verified assignment grants
// authority over one direct report. Rank alone never grants access.
type Level uint8

const (
	Unassigned Level = iota
	AgentLevel
	SupervisorLevel
	MainLevel
	OwnerLevel
)

// Authority is the verified role and its immediate parent. A peer, collaborator
// or reviewer works at the same level as any other member of the assignment.
type Authority struct {
	Role          Role
	Level, Parent Level
}

// Authority classifies the registered conversation kinds. Outside a task,
// ordinary interactive sessions belong to their owner. A room's private
// confirmations stay scoped to that room. The retired inbox has no caller.
func (k Kind) Authority() Authority {
	switch k {
	case KindMain:
		return Authority{Main, MainLevel, OwnerLevel}
	case KindSupervisor:
		return Authority{Supervisor, SupervisorLevel, MainLevel}
	case KindWorker:
		return Authority{Worker, AgentLevel, SupervisorLevel}
	case KindAssistant, KindScheduled, KindRoom:
		return Authority{Assistant, MainLevel, OwnerLevel}
	case KindGuest:
		return Authority{Guest, AgentLevel, Unassigned}
	}
	return Authority{}
}

func (k Kind) Role() Role { return k.Authority().Role }

// Member binds a worker to its actual chain. A directly supervised worker
// occupies the seat immediately below Main.
func Member(managed, hasSupervisor bool) Authority {
	a := KindWorker.Authority()
	switch {
	case !managed:
		a.Level, a.Parent = MainLevel, OwnerLevel
	case !hasSupervisor:
		a.Level, a.Parent = SupervisorLevel, MainLevel
	}
	return a
}

// Recipient resolves one upward hop. A missing parent never grants owner access.
func (a Authority) Recipient(main, supervisor string) string {
	switch a.Parent {
	case MainLevel:
		return main
	case SupervisorLevel:
		return supervisor
	}
	return ""
}

// Allows is the ceiling for both discovery and invocation, including tools
// explicitly granted to a derived role. Target ownership is checked at claim.
func (k Kind) Allows(tool string) bool {
	a := k.Authority()
	switch tool {
	case "decision_request":
		return a.Role == Main || k == KindRoom
	case "ask_escalate":
		return a.Role == Supervisor || a.Role == Main
	case "interaction_answer", "agent_send":
		return a.Role == Main || a.Role == Supervisor || a.Role == Assistant
	case "report_to_supervisor":
		return a.Role == Worker || a.Role == Supervisor
	}
	return true
}
