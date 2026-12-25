// A model by the name a person knows it by, for Settings › Models. A maker's list names its models; a gateway passes them
// on under ids of its own, and the makers' names read those too. An id that nobody named is made
// readable, and the id itself is only for the technical details.
import type { LauncherModels } from "./launcher-models";
import { currentModelRow } from "./session-models";
import { modelChipLabel } from "./tasks";

/** Written like an id: lower case and in one word. A name has a space or a capital. */
const idLike = (s: string) => s === s.toLowerCase() && !/\s/.test(s);
const letters = (s: string) => s.toLowerCase().replace(/[^a-z0-9]/g, "");
/** A name without what its list says of it in brackets, such as "(High)" or "(recommended)". */
const bare = (name: string) => name.replace(/\s*[(（[].*$/u, "").trim() || name.trim();
const words = (id: string) => id.replace(/\[[^\]]*\]$/, "").split(/[-_/:@\s]+/).filter(Boolean);
/** What an id carries at its end that is not the model: the level, which is said on its own, and the day it was made. */
const LEVEL = /^(?:minimal|low|medium|high|xhigh|max|ultra)$/;
const DAY = /^\d{6,8}$/;

function withoutTail(parts: string[], keep = 1): string[] {
  let end = parts.length;
  while (end > keep && (LEVEL.test(parts[end - 1]) || DAY.test(parts[end - 1]))) end--;
  return parts.slice(0, end);
}

/** The words of an id as a name: "example-v4-1-flash" is "Example V4.1 Flash". */
function readable(parts: string[]): string {
  const out: string[] = [];
  for (const w of parts) {
    if (/^\d+$/.test(w) && /\d$/.test(out.at(-1) ?? "")) out[out.length - 1] += `.${w}`;
    else out.push(/^[bcdfghjklmnpqrstvwxz]{2,4}$/.test(w) ? w.toUpperCase() : w[0].toUpperCase() + w.slice(1));
  }
  return out.join(" ");
}

/** The longest of the makers' names in `id`, with what the id says after it: with "Example 6.2" known, "relay-example-6-2-mini"
 *  is "Example 6.2 Mini". */
function knownName(id: string, known: readonly string[]): string {
  const flat = letters(id);
  let best = "", rest = "";
  for (const name of known) {
    const bareName = letters(name), at = flat.indexOf(bareName), after = flat.slice(at + bareName.length);
    // 6.2 is not 6.21, and a day behind the name is no version
    if (at < 0 || bareName.length <= letters(best).length || /^\d(?!\d{5})/.test(after)) continue;
    [best, rest] = [name, after];
  }
  if (!best) return "";
  const parts = words(id);
  let from = parts.length;
  while (from > 0 && letters(parts.slice(from).join("")).length < rest.length) from--;
  return [best, readable(withoutTail(parts.slice(from), 0))].filter(Boolean).join(" ");
}

/** The names that the lists read so far give the makers' models, to read a gateway's ids with. */
export function knownModelNames(lists: Iterable<LauncherModels>): string[] {
  const out = new Set<string>();
  for (const { models } of lists) for (const m of models) {
    const name = modelChipLabel(m.resolved || m.id, true) || (idLike(m.name) ? "" : bare(m.name));
    if (/\d/.test(name)) out.add(name);
  }
  return [...out];
}

/** The level in an id that names one ("example-4-xhigh"). */
export const levelInId = (id: string): string => words(id).findLast((w) => !DAY.test(w))?.match(LEVEL)?.[0] ?? "";

/** Model `id` by its name: the makers' for it, else its list's, else its own words. "" for a launcher's default whose
 *  model nobody says. */
export function plainModel(id: string, list?: LauncherModels | null, known: readonly string[] = []): string {
  const row = list?.models.length ? currentModelRow(list.models, id) : undefined;
  const raw = [row?.resolved, row?.id, id].find((v) => v && v !== "default") ?? "";
  if (!raw) return "";
  return knownName(raw, known) || modelChipLabel(withoutTail(raw.split("-")).join("-"), true) || (row && row.id !== "default" && !idLike(row.name) ? bare(row.name) : idLike(id) ? readable(withoutTail(words(raw))) : bare(id));
}

/** The models of a list by name, each once and in its order: not the entry that stands for its default, the ones it keeps
 *  back, nor an id somebody typed. */
export function offeredModels(list: LauncherModels | null | undefined, known: readonly string[] = []): string[] {
  return [...new Set((list?.models ?? []).filter((m) => !m.custom && !m.secondary && m.id !== "default").map((m) => plainModel(m.id, list, known)))];
}
