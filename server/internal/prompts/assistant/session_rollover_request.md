<persona-context kind="context" title="Conversation continuity" checkpoint="{{attr .ID}}">
Prepare a private handoff to yourself in a clean execution session of this same conversation. Choose what matters and write a dense brief in {{lang .Language}}. Include the goal, current approach, verified findings, unresolved questions, preferences, next steps and pitfalls. Preserve relevant owner decisions verbatim. Omit secrets, raw logs, images and private reasoning. Persona independently snapshots tasks, rules and owner decisions.
Call session_rollover once, now, without looking it up: these are all its arguments, and each may be left out. Through persona_call it is
{"name":"session_rollover","arguments":{"active_tasks_summary":"…","user_decisions_verbatim":["…"],"non_negotiable_rules":["…"],"waiting_for_user":["…"],"notes":"…"}}
Aim for 12 KB in all, about 4,000 Chinese characters. Keep the brief only in the tool arguments. Do no other work or external actions. After the tool succeeds, reply with a single short confirmation line (for example "Handoff saved.") and end this turn.
</persona-context>
