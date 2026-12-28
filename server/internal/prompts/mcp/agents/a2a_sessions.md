List the Agent sessions you can message: running ones (kind internal: machine_id, session_id, title, status) and the owner's external Agents (kind external, peer:<id>, one short line each). Offline sessions of the last 24 hours show only with prefix, the start of a session_id. presets true also lists the online computers you can start Agents on, with launchers and tiers. query finds the five external skills that best fit a need, as peer:<id>#skill:<sid> for a2a_read or a2a_send.

```json
{
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "max_bytes":{"type":"integer","minimum":4,"maximum":65536},"view":{"type":"string","enum":["head","tail"]},"cursor":{"type":"string","description":"next_cursor with same view and target"},"prefix":{"type":"string","description":"short directory by key or session ID prefix"},
    "machine_id": {"type": "string", "description": "Only this computer."},
    "presets": {"type": "boolean"},
    "query": {"type": "string", "maxLength": 200, "description": "Words describing the skill you need; searches the external Agents' approved cards."}
  }
}
```
