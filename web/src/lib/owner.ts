// The owner of the screen (GET /assistant `owner`): their name, their team, both photos and the hue they share with their assistant. A manager from before
// it sends none, and then there is no Names page, no welcome page and no owner line. The welcome page's one decision, whether it opens by
// itself, is here too, as it is made of the same answer.
import { useEffect, useRef } from "react";
import { api } from "./api";
import { isOwner } from "./assistant-snapshot";
import { keepChoice, storedValue } from "./compatibility";
import { fromShownManager, shownManager, stampedHeaders, useShownManager } from "./manager-choice";
import { managerOf, useRoster } from "./managers";
import { navigate, type Route } from "./router";
import { getState, onHubEvent, patchAssistant, useStore } from "./store";
import type { AssistantInfo, AssistantOwner } from "./types";

const HUES = ["red", "orange", "amber", "green", "teal", "blue", "purple", "pink"] as const;
/** The colour a person shares with their assistant; one this page does not know is grey. */
export type Hue = (typeof HUES)[number] | "gray";
export const hueOf = (hue: string | undefined): Hue => HUES.find((known) => known === hue) ?? "gray";

/** The owner an answer carries; null when it has none (an older manager) or one this page cannot read. */
export function ownerOf(answer: AssistantInfo | null | undefined): AssistantOwner | null {
  const owner: unknown = answer?.owner;
  return isOwner(owner) ? owner : null;
}
/** The answer identifies its manager even when it arrives before the roster. */
export const ownerManager = (answer: AssistantInfo | null) => answer?.manager || shownManager();
export const useOwner = () => useStore((s) => ownerOf(s.assistant));
/** The photo, when it is a picture the page may draw: never an address to fetch. */
export const photoOf = (owner: AssistantOwner | null | undefined, key: "photo" | "assistant_photo" = "photo") =>
  owner?.[key]?.startsWith("data:image/") ? owner[key] : undefined;

/** Changes the name, team or photos ("" clears the team or either photo); what is left out stays. */
export async function saveOwner(at: string, patch: Partial<Pick<AssistantOwner, "name" | "team" | "photo" | "assistant_photo">>): Promise<void> {
  const owner: unknown = await api("/assistant/owner", { method: "PUT", headers: stampedHeaders(at), json: patch });
  if (isOwner(owner) && ownerManager(getState().assistant) === at) patchAssistant({ owner });
}

// Changed on another device, or said to the assistant: the push carries the whole owner, so nothing is read again.
onHubEvent("assistant_owner", (msg) => {
  if (fromShownManager(msg) && isOwner(msg.owner)) patchAssistant({ owner: msg.owner });
});

const WELCOMED = "persona.welcome";

export function finishWelcome() {
  keepChoice(WELCOMED, "1");
}

/** Opens the welcome page instead of Main chat, once in this browser, when a fresh answer says that no name was ever chosen or that the
 *  assistant has none of its own. Decided once for each load: never over a link that was opened, never pulling back whoever went elsewhere. */
export function useWelcome(route: Route) {
  const atMain = route.name === "persona" && !route.at;
  const decided = useRef(false);
  // the answer a snapshot painted first is not the manager's word
  const answer = useStore((s) => s.assistantSnapshotManager === null ? s.assistant : null);
  const record = managerOf(useRoster(), useShownManager());
  useEffect(() => {
    if (decided.current) return;
    // the first run is the address the load opened at: a link keeps its page, and so does whoever went elsewhere before the answer
    if (!atMain) {
      decided.current = true;
      return;
    }
    if (!answer) return;
    const owner = ownerOf(answer);
    // whether the assistant has a name of its own is the roster's word, which may come after the answer
    if (owner?.chosen && !record) return;
    decided.current = true;
    if (!owner || (owner.chosen && !record?.unnamed) || storedValue(WELCOMED)) return;
    navigate({ name: "welcome" });
  }, [atMain, answer, record]);
}
