// What an Agent runs on, in the words of the row under its message box (views/chat/ConversationBar.tsx) and always in one order: the
// computer, the project's directory, the model, and how hard it thinks.
import { modelList, pillView, sessionModelHost } from "./session-models";
import { pillEffort, pillShortName } from "./model-words";
import { sessionLauncher } from "./model-switch";
import { placeOf } from "./session-place";
import type { TodoAgent } from "./todos";
import type { Session } from "./types";

/** The four; "" for one that is not known. Of an Agent whose row is gone its task still knows the computer and the directory. The names a
 *  launcher's list gives its models are used where that was read (useModelLists), and nothing is read for them here. */
export function runsOn(agent: Pick<TodoAgent, "cwd">, session: Session | undefined, computer: string): string[] {
  const { directory } = placeOf({ ...session, cwd: session?.cwd || agent.cwd || "" }, computer);
  if (!session) return [computer, directory, "", ""];
  const { model, effort } = pillView(session, modelList(session.machine_id, sessionLauncher(session), undefined, sessionModelHost(session)));
  return [computer, directory, model ? pillShortName(model) : "", effort ? pillEffort(effort) : ""];
}
