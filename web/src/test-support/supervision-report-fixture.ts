// The message Main gets when a worker with a lot to show stops: cut to fit, with every line the template can add to it.
import { formatPersonaEnvelope } from "../lib/injected";

export const STOPPED_REPORT = formatPersonaEnvelope({
  v: 1, id: "env_stopped", channel: "supervision", kind: "supervise", level: "triage", todo_ids: ["todo_oncall"], args: { count: "1" },
}, `📋 Supervision: 1 of the tasks you handed out need you
(This is a supervision message from Persona, not a message from the user.)
<persona-supervision level="triage" />

1. Task “Ask both on-call rotations” (todo_oncall, signal=worker_stopped): the worker ended its turn; on box session_id=agent-0001
   It said:
     1) The ticket is open and both engineers have joined.
     2) The feedback group is still closed to us; nothing was sent there.
   Evidence it gave:
   - ticket=1001, chat=group_a … [omitted 62 chars] … =engineer.b, card=message_1
   - Feedback group: not joined (2300 … [omitted 74 chars] … ary=engineer.c
   - ticket create (rc=0 … [omitted 310 chars] … read back: four questions, no private data.
   - (+1 more)
   Cut to fit this message: todo_get todo_oncall has the criteria evidence and agent_read session_id=agent-0001 mode=final_reply its Agent's whole last reply.
   spec_rev=0. Evidence ref: todo_get(id="todo_oncall", criterion=N). Reports require independent checks. Recheck missing, conflicting, expired or live evidence.
   #1 [met] source=agent:box/agent-0001
   #2 [met] source=agent:box/agent-0001
   Needs verification: #1 #2
   What the Agent said last:
   The ticket is open.

How to handle this signal:
- \`worker_stopped\`: Answer routine questions now via agent_send.
`);
