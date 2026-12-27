List computer connections, resource samples (samples over 30s are stale), configured launchers, machine_policy bounds, screen/browser controls, and the owner's IANA timezone. Pass include_models: true to see each model_profile tier's exact launcher and model before task_plan. Use only observed facts; call tool_info("machines_list") for placement guidance.

```json
{"type":"object","properties":{"include_models":{"type":"boolean","description":"Also list each model tier's launcher, model and guidance."}}}
```
