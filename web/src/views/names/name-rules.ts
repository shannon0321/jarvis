// What a name may be, a person's and an assistant's alike, as it is checked while it is typed. The hub and the manager judge the same when it
// is saved.
import { isProductName } from "../../lib/compatibility";
import { NAME_MAX } from "../../lib/managers";

export type NameProblem = "empty" | "reserved" | "long" | "characters" | "same";

/** Control characters, and the formatting ones that would let a name show as another. */
const UNSEEN = /[\p{Cc}\u061C\u200E\u200F\u202A-\u202E\u2066-\u2069]/u;

/** Why a team cannot be saved: it is held to a name's rule, but none is fine and no word is taken. */
export function teamProblem(team: string): NameProblem | null {
  const own = team.trim();
  if ([...own].length > NAME_MAX) return "long";
  return UNSEEN.test(own) ? "characters" : null;
}

/** Why `name` cannot be taken beside `other`, the other one of the two; null when it can. */
export function nameProblem(name: string, other: string): NameProblem | null {
  const own = name.trim();
  if (!own) return "empty";
  if (isProductName(own)) return "reserved";
  if ([...own].length > NAME_MAX) return "long";
  if (UNSEEN.test(own)) return "characters";
  return own.toLocaleLowerCase() === other.trim().toLocaleLowerCase() ? "same" : null;
}
