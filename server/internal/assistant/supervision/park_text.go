package supervision

// ParkElse is what a refused park is told to do instead.
const ParkElse = "A task that waits for nothing does not wait: decide it yourself and send the agent on (agent_send), send " +
	"the work back (rework), or end it (accept or close); a decision for Main or the owner is asked (report_to_supervisor " +
	"question or blocked, or your runtime's native question tool), never waited on."
