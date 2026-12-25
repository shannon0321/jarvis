Check what a worker did on its own computer: one quick non-interactive shell command there. Read and test only. Never change files, and never merge, push, deploy, send or delete. Only computers your workers are on. {{template "shared/read_scope" .}} Keep exit_code and timed_out. For retained output pass machine and cursor without command.

```json
{"type":"object","required":["machine"],"properties":{"max_bytes":{"type":"integer","minimum":4,"maximum":65536},"view":{"type":"string","enum":["head","tail"]},"cursor":{"type":"string","description":"next_cursor with same view and target"},"machine":{"type":"string","description":"id or name"},"command":{"type":"string"},"cwd":{"type":"string","description":"default ~"},"timeout_seconds":{"type":"integer","minimum":1,"maximum":120,"description":"default 20"}}}
```
