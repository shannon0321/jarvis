package proto

import (
	"encoding/json"
	"slices"
)

// StopCause is node-observed session provenance, not a reason supplied by the assistant.
type StopCause string

const (
	StopUnknown       StopCause = ""
	StopUser          StopCause = "user"
	StopIdle          StopCause = "idle"
	StopTaskCompleted StopCause = "task_completed"
	StopRestart       StopCause = "restart"
	// StopExit: the Agent was told to quit (/exit, /quit sent through Persona): its session ended (#10355). Like a
	// user stop it never permits a supervisor resume; unlike one, the main conversation may resume it for the owner
	// (AllowsDelegatedResume).
	StopExit StopCause = "exit"
	// StopResumeFailed: the assistant's own resume of an Agent that stopped without the user (one of the causes above
	// that allow it) did not bring it up (#11441). The user did nothing, so the assistant may try again.
	StopResumeFailed StopCause = "resume_failed"
	// StopCompactFailed: the Agent quit while the node compacted it before a message (an update it was steered into,
	// a crash), as a step of Persona's own, not the user's (#11441).
	StopCompactFailed StopCause = "compact_failed"
	// Gateway failures are observed from the latest failed turn after its process exits. Explicit user stops win.
	StopUsageLimit     StopCause = "usage_limit"
	StopTransientError StopCause = "transient_error"
)

func (c StopCause) String() string {
	switch c {
	case StopUser, StopIdle, StopTaskCompleted, StopRestart, StopExit, StopResumeFailed, StopCompactFailed, StopUsageLimit, StopTransientError:
		return string(c)
	default:
		return "unknown"
	}
}

func (c StopCause) AllowsSupervisorResume() bool {
	return c == StopIdle || c == StopTaskCompleted || c == StopRestart || c == StopResumeFailed || c == StopCompactFailed || c == StopUsageLimit || c == StopTransientError
}

// AllowsDelegatedResume: the main conversation may resume the Agent for the owner (agent_send with resume, the
// node's session.start with resume_delegated): every cause a supervisor may resume, and an Agent that ended without an
// owner's Stop, told to quit (exit) or ended on its own (unknown, the empty cause). Never an owner's Stop (user), and
// never a cause this build does not know, which may be a stop of the owner's.
func (c StopCause) AllowsDelegatedResume() bool {
	return c.AllowsSupervisorResume() || c == StopExit || c == StopUnknown
}

// Actors is a set of who may act on a session, on the wire the list of their names, so that clients need not derive it
// from stop causes. The zero value says nothing (an older node did not report it); NoActors is a set known empty.
type Actors uint8

const (
	ActorOwner      Actors = 1 << iota // the owner, in the app
	ActorAssistant                     // the main conversation, on the owner's behalf
	ActorSupervisor                    // the supervision flows, on their own
	actorsKnown
)

// NoActors is the set of nobody.
const NoActors = actorsKnown

var actorNames = []string{"owner", "assistant", "supervisor"}

// ResumeActors is who may bring a stopped Agent back, as its node knows it: cause is why it stopped, delegated whether
// the node takes a delegated resume of it, resumable whether it can be resumed at all.
func ResumeActors(cause StopCause, delegated, resumable bool) Actors {
	if !resumable {
		return NoActors
	}
	who := actorsKnown | ActorOwner
	if cause.AllowsSupervisorResume() {
		who |= ActorAssistant | ActorSupervisor
	} else if delegated && cause.AllowsDelegatedResume() {
		who |= ActorAssistant
	}
	return who
}

// Has reports whether who is in the set; false when the set is unknown.
func (a Actors) Has(who Actors) bool { return a&who != 0 }

// Known reports whether the set says anything.
func (a Actors) Known() bool { return a != 0 }

// List is the set's names.
func (a Actors) List() []string {
	out := []string{}
	for i, name := range actorNames {
		if a&(1<<i) != 0 {
			out = append(out, name)
		}
	}
	return out
}

func (a Actors) MarshalJSON() ([]byte, error) { return json.Marshal(a.List()) }

// UnmarshalJSON keeps the names it knows of a newer peer's list; anything else says nothing.
func (a *Actors) UnmarshalJSON(b []byte) error {
	var names []string
	if json.Unmarshal(b, &names) != nil || names == nil {
		*a = 0
		return nil
	}
	*a = actorsKnown
	for _, name := range names {
		if i := slices.Index(actorNames, name); i >= 0 {
			*a |= 1 << i
		}
	}
	return nil
}
