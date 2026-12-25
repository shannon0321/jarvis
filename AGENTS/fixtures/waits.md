# waits

Fixture directory `spec/fixtures/waits/`.

`agy_schedule.json` is one Agent that calls `schedule` and ends its turn, told from the transcript to the screen, so that no side can
drift from the next one. Each step is checked by the side that owns it:

| Step | Reads | Writes | Test |
| --- | --- | --- | --- |
| node | `transcript` | `session.facets.timers`, `session.loop` | `node/harness/agy` |
| manager, the row | `session` without `wait`, at `now` | `session.wait` | `assistant/sessionwait` |
| manager, the task | `todo` and `session` | `view` | `assistant/todo/projection` |
| web | `todo` with `view`, and `session` | the word, the mark and the line: 等待中, a clock, 定时器 · the time | `web/src/lib/waits.test.ts` |
