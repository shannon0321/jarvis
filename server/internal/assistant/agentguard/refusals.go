package agentguard

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// Replacement is how to go on without a stopped Agent that may not be resumed.
const Replacement = "start a replacement: for its task, task_plan with todo_id (the task's todo id); " +
	"for work on no task, task_plan without todo_id"

// ResumeRefused is why stopped Agent label on machine may not be resumed by this caller (forOwner: the main
// conversation's agent_send; nodeTakes: its row says that its node takes a resume for the owner), and what to do
// instead. A row that does not say so tells nothing about the node's age. Nothing was started or sent.
func ResumeRefused(label, machine string, cause proto.StopCause, forOwner, nodeTakes bool) string {
	switch {
	case cause == proto.StopUser:
		return fmt.Sprintf("%s was stopped by the owner (stop cause is user): only the owner's Resume on its terminal page brings "+
			"it back. Ask the owner to press Resume there (give that instruction separately from the choices on a decision "+
			"card), or %s. Nothing was started or sent", label, Replacement)
	case cause.AllowsDelegatedResume() && !forOwner:
		return fmt.Sprintf("%s ended without the owner's Stop (stop cause is %s): only the main conversation's own agent_send may "+
			"resume it for the owner, or the owner with Resume on its terminal page; or %s. Nothing was started or sent",
			label, cause, Replacement)
	case cause.AllowsDelegatedResume() && !nodeTakes:
		return fmt.Sprintf("%s ended without the owner's Stop (stop cause is %s), but the node on %s does not offer to resume it for "+
			"the owner: ask the owner to press Resume on its terminal page, or %s. Nothing was started or sent", label, cause, machine,
			Replacement)
	}
	return fmt.Sprintf("%s cannot be resumed by the assistant: stop cause is %s. Only the owner's Resume on its terminal page "+
		"brings it back (give that instruction separately from the choices on a decision card), or %s. Nothing was started "+
		"or sent", label, cause, Replacement)
}

// CompactFailedState is where the Agent stands after a compaction of its nearly full context failed: resumed says it
// was resumed for the send, quit that the node saw it quit meanwhile (the receipt never says it rests when it does not
// run).
func CompactFailedState(resumed, quit bool) string {
	switch {
	case resumed && quit:
		return "It was resumed, but its process quit again (see what its terminal shows above); it is stopped as " +
			"compact_failed, so you may resume it again once that is dealt with"
	case resumed:
		return "It was resumed and runs with its context as it was"
	case quit:
		return "Its process quit (see what its terminal shows above); it is stopped as compact_failed, so you may " +
			"resume it once that is dealt with"
	}
	return "It keeps running with its context as it was"
}

// CompactFailed is a send whose compaction of a nearly full context failed (the node's compact_failed): nothing was
// sent; where the agent stands and what to do instead. resumed: the agent was resumed for it. The node says when the
// agent quit meanwhile (agent_quit): then it is stopped again, recorded as compact_failed, which the assistant may
// resume (#11441); the receipt never says it rests when it does not run.
func CompactFailed(label, machine string, err error, resumed bool) error {
	quit := agentQuit(err)
	state := CompactFailedState(resumed, quit)
	return fmt.Errorf("could not compact %s on %s before your text: %w. %s; nothing was sent. Send again to try once "+
		"more, or, if it cannot be compacted, start a replacement (read this one with agent_read and give it what it "+
		"needs): for its task, task_plan with todo_id (the task's todo id); for work on no task, "+
		"task_plan without todo_id in its directory", label, machine, err, state)
}

// agentQuit: a node's compact_failed says the agent quit while it was compacted (refusal data agent_quit).
func agentQuit(err error) bool {
	var re *rpc.Error
	if !errors.As(err, &re) || len(re.Data) == 0 {
		return false
	}
	var d struct {
		AgentQuit bool `json:"agent_quit"`
	}
	return json.Unmarshal(re.Data, &d) == nil && d.AgentQuit
}

// ResumeFailed is a resume that did not happen, with why and what to do instead.
func ResumeFailed(label, machine string, err error) error {
	return fmt.Errorf("could not resume %s on %s: %w. Nothing was sent; start a replacement instead (read this one with "+
		"agent_read and give it what it needs): for its task, task_plan with todo_id (the task's todo id); "+
		"for work on no task, task_plan without todo_id in its directory", label, machine, err)
}

const overSaid = "%s on %s had already ended its turn: nothing was interrupted, and its background work is still running " +
	"(it can be stopped in the terminal on that computer). Do not tell the user it stopped."

// TurnActive includes turns paused for input or approval.
func TurnActive(c proto.Session) bool {
	return c.Status == proto.StatusWorking || c.Status == proto.StatusBlocked
}

// InterruptReceipt describes the settled stop and, for a follow-up, how it was delivered.
func InterruptReceipt(label, machine string, settleWait time.Duration, working, over, stopped, followUp, queued bool) string {
	if !followUp {
		if !working {
			return fmt.Sprintf("%s on %s was not working: nothing to stop.", label, machine)
		}
		if over {
			return fmt.Sprintf(overSaid, label, machine)
		}
		if !stopped {
			return fmt.Sprintf("Asked %s on %s to stop, but its turn has not ended yet: it still reads as working after %s. "+
				"Do not tell the user it stopped; look again with agent_read before counting on it.", label, machine, settleWait)
		}
		return fmt.Sprintf("Stopped %s on %s: its turn was cut off, the session stays (agent_send to go on). What it did already is not undone.",
			label, machine)
	}
	if !working {
		return fmt.Sprintf("%s on %s was not working: sent the new instruction.", label, machine)
	}
	if over {
		said := fmt.Sprintf(overSaid, label, machine)
		if queued {
			return said + " The new instruction is queued behind what it is doing now and is read when that ends."
		}
		return said + " The new instruction was sent."
	}
	if !stopped {
		return fmt.Sprintf("Asked %s on %s to stop, but its turn has not ended yet (it still reads as working after %s): the new "+
			"instruction is queued and is read only when that turn ends. Do not tell the user it stopped; look again with agent_read.",
			label, machine, settleWait)
	}
	if queued {
		return fmt.Sprintf("Stopped %s on %s; the new instruction is queued behind what it is doing now and is read when that ends. "+
			"What it did already is not undone.", label, machine)
	}
	return fmt.Sprintf("Stopped %s on %s and sent the new instruction. What it did already is not undone.", label, machine)
}
