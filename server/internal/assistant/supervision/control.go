package supervision

import "github.com/shannon0321/jarvis/server/internal/todorecord"

type Control = todorecord.Control

const (
	Running         = todorecord.Running
	WaitingHuman    = todorecord.WaitingHuman
	WaitingExternal = todorecord.WaitingExternal
	ReadyForReview  = todorecord.ReadyForReview
	Done            = todorecord.Done
)

func Quiescent(phase string) bool { return todorecord.Quiescent(phase) }
