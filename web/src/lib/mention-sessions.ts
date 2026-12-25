import { listedKeys, rowKey } from "./child-sessions";
import { foldRows } from "./folded-rows";
import { sessionTitle } from "./format";
import { agentLabel, folderName } from "./mentions";
import { inMadeUpFolder, projectName } from "./session-place";
import { byTime } from "./times";
import type { Session } from "./types";

/** The sessions this page holds, each once (#12983): the chats opened here as their complete rows (the store's
 *  `sessions`), then the Agents list's rows of the others (`sessionSummaries`). A paging hub pushes no `sessions`
 * , so an Agent nobody opened here is only in the list. Child sessions fold into their parent,
 *  as in every list (#5120). */
export function pageSessions(sessions: Record<string, Session[]>, listed: readonly Session[], conversations: readonly Session[] = []): Session[] {
  const complete = Object.values(sessions).flat();
  const seen = listedKeys(complete);
  for (const s of [...conversations, ...listed]) {
    const key = rowKey(s.machine_id, s.session_id);
    if (seen.has(key)) continue;
    seen.add(key);
    complete.push(s);
  }
  return foldRows(complete.filter((s) => !s.archived && !s.deleted));
}

/** Match every word across the conversation's visible identity and its machine and workspace metadata. */
export function otherSessions(all: Session[], except: string | undefined, query: string, machineName: (id: string) => string = (id) => id): Session[] {
  const terms = query.trim().toLowerCase().split(/\s+/).filter(Boolean);
  const phrase = terms.join(" ");
  return all.flatMap((session) => {
    if (`${session.machine_id}/${session.session_id}` === except) return [];
    const title = sessionTitle(session).toLowerCase().replace(/\s+/g, " ");
    const id = session.session_id.toLowerCase();
    const fields = [session.title, session.cwd, session.workspace_cwd, session.repo_root, session.worktree, session.workspace_id,
      session.space_name, session.space_id, session.space_kind, session.machine_id, machineName(session.machine_id),
      agentLabel(session), session.source_kind, session.host]
      .map((field) => field?.toLowerCase() ?? "");
    if (!terms.every((term) => title.includes(term) || id.startsWith(term) || fields.some((field) => field.includes(term)))) return [];
    const score = !phrase ? 0 : Number(title.startsWith(phrase) || id.startsWith(phrase)) * 2 +
      terms.filter((term) => title.includes(term) || id.startsWith(term)).length;
    return [{ session, score }];
  }).sort((a, b) => b.score - a.score || byTime(b.session.updated_at, a.session.updated_at)).map(({ session }) => session);
}

export function sessionDetail(s: Session, machineName?: string): string {
  return [...new Set([machineName, agentLabel(s), inMadeUpFolder(s) ? projectName(s) : folderName(s.cwd)].filter(Boolean))].join(" · ");
}
