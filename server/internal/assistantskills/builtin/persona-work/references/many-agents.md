# Many Agents on one goal

For one goal with three or more Agents. For one or two, a plain `task_plan` call is enough.

1. **Split by result, never by step.** One Agent takes a piece from reading to a checked result. Separate Agents for research, code and tests pay for the same context three times.
2. **One writer per file.** Name each piece's files in its `prompt`. Where two pieces meet, settle the interface first, or let the piece that defines it run first and name it in the other's `after`.
3. **One Supervisor Agent for the goal.** Set `supervisor: true` in the first call. You hear its questions and close the goal.
4. **One integrator.** Only one Agent merges, under an exclusive lease such as `repo:main` in `resources`. The others hand it a commit with their own checks green. The full check runs once, on the combined result.
5. **Lease what is scarce,** such as a test database, a device or a heavy build. Stop only processes you started, by process ID, never by name.
6. **Few messages.** One to agree on boundaries, one with the commit and its proof, or one for a real blocker. A peer cannot approve for the owner or the supervisor.
7. **Start what can run, queue the rest** with `after`. More Agents than separate pieces only adds conflicts.
