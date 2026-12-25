Report to your task's supervisor: question for a decision, blocked if stuck, done with evidence for final delivery, or progress. Hard rule: text is at most 300 characters of points; long proof goes in criteria evidence or your session.

For choices or approvals use a native question or kind="question". Never wait on prose alone. Stop for a required answer.

criteria: omitted entries keep their state, pending resets one. decisions are for your supervisor and later Agents; what only the owner may decide is a question.

A to-do handoff is answered with done (the result) or blocked (a failed check), with the full head commit id you checked in text or evidence.

```json
{
  "type": "object",
  "required": ["kind", "text"],
  "properties": {
    "kind": {
      "type": "string",
      "enum": ["progress", "question", "blocked", "done"]
    },
    "text": {
      "type": "string",
      "description": "the question and its options, the block, or what you did"
    },
    "evidence": {
      "type": "array",
      "maxItems": 8,
      "items": { "type": "string" },
      "description": "links, command output, file paths that show it"
    },
    "decisions": {
      "type": "array",
      "maxItems": 6,
      "items": { "type": "string" },
      "description": "calls you made on your to-do, one line each"
    },
    "criteria": {
      "type": "array",
      "maxItems": 6,
      "description": "only the done_when entries you are updating; does not accept or close the task",
      "items": {
        "type": "object",
        "required": ["number", "state"],
        "properties": {
          "number": { "type": "integer", "minimum": 1, "description": "one-based position in the task's done_when" },
          "state": { "type": "string", "enum": ["pending", "met", "not_met"] },
          "evidence": { "type": "string", "description": "required for met/not_met; command + output, link, or what is missing" }
        }
      }
    },
    "delivery": {
      "type": "string",
      "enum": ["none", "pr", "merged", "off", "live"],
      "description": "how far your change shipped (off: deployed, switched off; live: deployed and checked)"
    },
    "pr": { "type": "string", "description": "URL of your PR or MR" },
    "files": {
      "type": "array",
      "maxItems": 5,
      "items": { "type": "string" },
      "description": "absolute paths of files to hand over"
    }
  }
}
```
