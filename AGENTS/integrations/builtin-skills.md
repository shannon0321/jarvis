# Built-in skills

Each subdirectory of `server/internal/assistantskills/builtin/` is a skill shipped with personad. Only skills Persona may redistribute go here (the license allows it, or we
wrote them), each registered in `Redistributable` in `embed.go` (`TestBuiltinsAreRedistributable` guards it). A skill copied
from elsewhere that may not be redistributed belongs in the user's own space, `~/.persona/skills/`.

How they reach a Claude conversation on every launcher is in
[Prompts and agent tools](../05-prompts-and-agent-tools.md#size-is-a-cost).
