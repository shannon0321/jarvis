// Launchers as the hub lists them (spec/fixtures/launchers/listed.json). Each says what its sessions can do, in the words
// of the server's own description, which server/internal/harnesspolicy/launcher_test.go holds the file to.
import fixture from "../../../spec/fixtures/launchers/listed.json";
import type { Launcher } from "../lib/types";

/** `l` as the hub lists it: with what the sessions of its CLI can do, unless it says so itself. A row that says how it
 *  takes a first message or which permission modes it has is described that way. */
export function described<L extends Partial<Launcher>>(l: L): L & Pick<Launcher, "harness"> {
  const like = (match: (own: (typeof fixture.launchers)[number]) => boolean) => fixture.launchers.find(match)?.harness;
  const harness = l.harness ?? like((own) => own.source === "codex_app" && own.source === l.source)
    ?? like((own) => own.agent_type === (l.agent_type || l.agent || "claude")) ?? like((own) => own.name === "paseo-grok");
  return { ...l, harness: { ...harness, ...(l.permission_modes && { supported_permission_modes: l.permission_modes }),
    ...(l.prompt_optional !== undefined && { prompt_optional: l.prompt_optional }) } as Launcher["harness"] };
}
