package nodeproto

// SessionCreateDir: session.start takes create_dir to safely create a single-level directory
// for a new session when its parent exists and it is not a managed or worktree path.
const SessionCreateDir = "session_create_dir_v1"

func init() { Announced = append(Announced, SessionCreateDir) }
