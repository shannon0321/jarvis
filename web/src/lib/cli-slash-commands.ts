import type { SkillSource } from "./skill-mentions";
import { api, credentialOwner, enc, sessionPath } from "./api";
import type { ComposerCommand } from "./extension-prompts";
import type { SlashCommand, SlashCommandCatalog } from "./types";

export type SlashTarget = { machine: string; session: string; source?: SkillSource; cwd?: string; launcher?: string } | { machine: string; launcher: string; cwd: string };

export function launchSlashTarget(machine: string, launcher: string, cwd: string, advertised: boolean): SlashTarget | undefined {
  if (machine && launcher && cwd && advertised) {
    return { machine, launcher, cwd };
  }
}

function pathFor(target: SlashTarget): string {
  if ("session" in target) return sessionPath(target.machine, target.session) + "/slash-commands";
  const params = new URLSearchParams({ launcher: target.launcher, cwd: target.cwd });
  return `/machines/${enc(target.machine)}/slash-commands?${params}`;
}

// Older sessions and launch drafts have text commands only. Adapt them at ingress.
export function commandSource(target: SlashTarget): SkillSource {
  if ("session" in target && target.source?.commands) return target.source;
  const path = pathFor(target);
  return {
    manager: "", environment: JSON.stringify(target), commands: true,
    async catalog(signal) {
      const { commands } = await api<SlashCommandCatalog>(path, { signal });
      return { catalog_version: 1, complete: true, skills: [], commands };
    },
  };
}

// Keep only the execution hint for a command the owner may send after closing the picker.
const hints = new Map<string, readonly SlashCommand[]>();
function hintKey(target: SlashTarget): string {
  return JSON.stringify([credentialOwner(), pathFor(target), target.cwd, target.launcher]);
}

export function rememberCommands(target: SlashTarget, rows: readonly SlashCommand[] | undefined) {
  if (hints.size >= 64) hints.clear();
  if (rows) hints.set(hintKey(target), rows);
  else hints.delete(hintKey(target));
}

export function catalogCommand(target: SlashTarget, text: string, attachments: number): SlashCommand | undefined {
  if (attachments || /[\r\n]/.test(text.trim())) return;
  const name = text.trim().split(/\s/, 1)[0];
  if (!name.startsWith("/")) return;
  return hints.get(hintKey(target))?.find((row) => row.name === name);
}

export function cliSlashRows(rows: readonly SlashCommand[]): ComposerCommand[] {
  return rows.map((row) => ({
    key: `cli:${row.name}`, word: row.name, text: row.name + " ",
    desc: [row.argument_hint, row.description].filter(Boolean).join(" · "),
    native: row.source, terminalOnly: row.execution === "unavailable",
  }));
}

export function slashQuery(draft: string): string | null {
  return /^\/(\S*)$/.exec(draft)?.[1].toLowerCase() ?? null;
}
