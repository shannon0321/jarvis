Inspect the full JSON Schema, core usage rules, boundaries, and level-2 reference topics for any Persona tool authorized in this session (both declared eager tools and deferred tools behind persona_call). Omit topic for the full schema, core guide, and topic index; pass topic for detailed procedures, examples, and pitfalls. Pure read-only.

```json
{
  "type": "object",
  "additionalProperties": false,
  "required": ["name"],
  "properties": {
    "name": {
      "type": "string",
      "description": "Exact tool name to inspect (e.g. task_plan, agent_send, watch_register)."
    },
    "topic": {
      "type": "string",
      "description": "Optional reference topic from the tool's level-1 topics index."
    }
  }
}
```
