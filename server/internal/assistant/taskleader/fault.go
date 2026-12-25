package taskleader

import "github.com/shannon0321/jarvis/server/internal/proto"

// RouteFault is where a worker's turn_error fault of error class goes (workerror.Class): a class a supervisor Agent
// cannot remedy (the owner must act, or the conversation cannot continue) goes to the conversation that dispatches the
// work; a transient or unknown one stays with the supervisor, as Route sends every fault.
func RouteFault(class string) Destination {
	if class == proto.TurnErrorUser || class == proto.TurnErrorUnrecoverable {
		return ToMain
	}
	return ToSupervisor
}
