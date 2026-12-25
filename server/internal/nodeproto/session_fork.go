package nodeproto

const SessionFork = "session_fork_v1"

const MethodSessionFork = "session.fork"

func init() { Announced = append(Announced, SessionFork) }
