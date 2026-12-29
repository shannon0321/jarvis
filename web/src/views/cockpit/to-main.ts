// The owner's words about a task on their way to Main, from the box at its foot or from its question in the tray.
import { t } from "../../i18n";
import { focusComposer } from "../../lib/card-keys";
import { withContexts } from "../../lib/context-xml";
import { mainConversation } from "../../lib/conversation-role";
import { dropEcho, leaveToList, sendEcho, settleEcho, useAway } from "../../lib/decision-echo";
import { uuid } from "../../lib/format";
import { interactionTitle } from "../../lib/interaction-ask";
import { addContext } from "../../lib/links";
import { flashLit } from "../../lib/lit";
import type { MissionNeed } from "../../lib/mission";
import { outboxKey, prefillPersona, queueToSession, retryOutboxEntry } from "../../lib/outbox";
import { leaveColumn } from "../../lib/panel";
import { href, navigate, routeAt } from "../../lib/router";
import { getState, useStore, type State } from "../../lib/store";
import { isPersonalTodo } from "../../lib/todo-actions";
import type { Todo } from "../../lib/todos";
import { mediaMatches, PHONE } from "../../lib/viewport";
import { toast } from "../../ui/atoms";
import { END, leaveAt } from "../chat/chat-scroll-place";
import { ownerOnly } from "../chat/PermissionCard";
import { pullOut } from "./pull-out";

/** How long the task's card stays lit once the words have landed. */
const LANDED_MS = 1200;
/** The hub has the message: within this the manager has said whose the question is. */
const WORD_MS = 5000;

/** A task as a message names it: the reference Main reads, with no words of its own. */
const taskRef = (todo: Todo) => ({ kind: "context" as const, title: todo.title, url: href({ name: "todos", id: todo.id }), text: "", attrs: { todo_id: todo.id } });

/** The message Main gets: the task it is about, then the words; `pictures` go with it, and need none. */
export const aboutTask = (todo: Todo, words: string, pictures = false) => withContexts([taskRef(todo)], words, pictures);

/** The task whose question in the tray can be left to Main: a worker's, not a reminder of the owner's own, nor one only the owner answers,
 *  nor work that stopped, which has a way of its own (Recovery.tsx). */
export function askedTask({ action, todo }: MissionNeed): Todo | undefined {
  if (!todo || isPersonalTodo(todo) || action.kind === "task_action" && action.action.kind !== "question"
    || action.kind === "interaction" && ownerOnly(action.interaction)) return undefined;
  return todo;
}

/** A question as words of a message: a permission by what its Agent says it is for, never by the command or the path it would run. */
function inWords({ action, ask }: MissionNeed): string {
  if (action.kind !== "interaction" || action.interaction.kind !== "permission") return ask;
  const said = (action.interaction.tool_input as { description?: unknown } | undefined)?.description;
  return typeof said === "string" && said.trim() || interactionTitle(action.interaction);
}

/** Puts the question `need` of `todo` in Main's box, unsent, for the owner to add to or send as it is: the task goes on the box as the
 *  message's reference, the question as words under what is there. The question waits on in the tray. */
export async function draftToMain(todo: Todo, need: MissionNeed) {
  const key = await prefillPersona(t("cockpit.hand_to_main_words", { question: inWords(need) }));
  addContext(key, { id: uuid(), ...taskRef(todo) });
}

const overMain = () => routeAt(location.href)?.name === "persona";

/** Message `id` about `todo` has set off from `words` in its box. Beside Main the words go to their bubble, and `lift` hides them where
 *  they were; a column that lies over the page makes way for them. Beside another page a line says where they went. Resolves once that is
 *  seen. */
export async function carryToMain({ id, sid, todo, words, lift }: { id: string; sid: string; todo: string; words: HTMLElement; lift: () => void }) {
  const covers = Boolean(words.closest("[data-rail]:not([data-rail=standing])")), phone = mediaMatches(PHONE);
  if (!overMain()) {
    if (covers) leaveColumn();
    return toast(t("cockpit.sent_to_main"), "ok", { label: t("cockpit.see_in_main"), run: () => { leaveAt(sid, END); navigate({ name: "persona" }); } });
  }
  await pullOut(id, words, () => {
    lift();
    // by then it can have been closed, or show something else, by hand
    if (!covers || !words.isConnected) return;
    leaveColumn();
    // what comes to mind next is typed in the chat, without waiting for the landing
    if (!phone) focusComposer();
  }, !phone);
  flashLit(todo, LANDED_MS);
}

/** Leaves the question a task asks to Main, in `words`, with one press. It is answered with that: it goes from the tray as any answer does and is
 *  back there if the message is refused, which the message says. Whose it is once Main has it is the manager's to say: a start that failed or a
 *  run that was cut off is Main's until it has answered, then the owner's again if nothing changed; any other question stays the owner's, so its
 *  card comes back once the hub has had the words. `card`: the one in the tray that goes, by default that of work that broke off. */
export function useHandOver(todo: Todo, words: string, card = { id: todo.id, revision: todo.view?.since ?? "" }) {
  const main = mainConversation(useStore((s) => s.assistant));
  const text = aboutTask(todo, words), { id, revision } = card;
  const messageIn = (s: State) => main?.mid ? s.outbox[outboxKey(main.mid, main.sid)]?.findLast((entry) => entry.text === text) : undefined;
  const message = useStore(messageIn);
  const away = useAway()(card);

  const hand = () => {
    // as it is now: pressed twice, the first press is not drawn yet
    const last = messageIn(getState());
    if (!main?.mid || last?.state === "sending") return;
    const { mid, sid } = main, asked = new Set([id]);
    const answer = sendEcho([{ id, version: revision, tells: [] }]);
    dropEcho(answer); // the message is all that Main shows of it
    const { sent } = last?.state === "failed" ? retryOutboxEntry(mid, sid, last.id) : queueToSession(mid, sid, { text });
    void sent.then((went) => went ? setTimeout(leaveToList, WORD_MS, asked) : settleEcho(answer, asked));
  };
  return {
    hand: main?.mid ? hand : undefined,
    sending: message?.state === "sending",
    handed: away,
  };
}
