One quick non-interactive shell command. Delegate code or multi-step work. {{template "shared/read_scope" .}} Keep exit_code and timed_out. Supply command once. For retained output pass machine and cursor without command.

```json
{"type":"object","required":["machine"],"properties":{"max_bytes":{"type":"integer","minimum":4,"maximum":65536},"view":{"type":"string","enum":["head","tail"]},"cursor":{"type":"string","description":"next_cursor with same view and target"},"machine":{"type":"string","description":"id or name"},"command":{"type":"string"},"cwd":{"type":"string","description":"default ~"},"timeout_seconds":{"type":"integer","minimum":1,"maximum":120,"description":"default 20"}}}
```
