Run one quick non-interactive shell command on an online macOS or Linux computer (default 20s, max 120s) for fast checks or verification. Delegate coding, edits, or multi-step work to an Agent via task_plan or agent_send. {{template "shared/read_scope" .}} Keep exit_code and timed_out; pass machine and cursor without command to page retained output, and call tool_info("machine_exec") for limits.

```json
{"type":"object","required":["machine"],"properties":{"max_bytes":{"type":"integer","minimum":4,"maximum":65536},"view":{"type":"string","enum":["head","tail"]},"cursor":{"type":"string","description":"next_cursor with same view and target"},"machine":{"type":"string","description":"id or name"},"command":{"type":"string"},"cwd":{"type":"string","description":"default ~"},"timeout_seconds":{"type":"integer","minimum":1,"maximum":120,"description":"default 20"}}}
```
