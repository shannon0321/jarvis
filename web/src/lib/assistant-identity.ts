// The sidebar head and conversation title share the same live or remembered assistant identity, and every text that
// names the assistant (`{assistant}`) says that name.
// Display only: the remembered identity never changes routing or the current manager.
import { createElement, type ComponentType } from "react";
import { setAssistantName } from "../i18n";
import { chosenManager, pickedName, shownIdentity, shownManager, useChosenManager, useShownIdentity, useShownManager, type ShownIdentity } from "./manager-choice";
import { currentRoster, managerOf, useRoster, type ManagerList } from "./managers";

/** What an assistant is called: "Persona" while it has no name of its own (the hub says so with `unnamed`). */
const shownName = (m: { name: string; unnamed?: boolean }) => (m.unnamed ? "Persona" : m.name);

/** The current assistant as the app shows it: the roster's, or before the roster is read the remembered one. */
function identityOf(roster: ManagerList | null, current: string, remembered: ShownIdentity | null, picked: string | null): ShownIdentity | null {
  const record = managerOf(roster, current);
  if (record && !record.installing) {
    const name = shownName(record);
    return name === record.name ? record : { id: record.id, name };
  }
  if (roster) return null;
  return picked ? { id: picked, name: remembered?.id === picked ? remembered.name : pickedName() ?? picked } : remembered;
}

export function useAssistantIdentity(): ShownIdentity | null {
  return identityOf(useRoster(), useShownManager(), useShownIdentity(), useChosenManager());
}

/** What `{assistant}` says: the name the sidebar shows, "Persona" without one. */
export function assistantName(): string {
  return identityOf(currentRoster(), shownManager(), shownIdentity(), chosenManager())?.name ?? "Persona";
}
setAssistantName(assistantName);

/** assistantName(), drawing again when it may have changed: for what a new name would not reach by itself (a memo,
 *  a cached result of t()). */
export function useAssistantName(): string {
  useShownIdentity();
  useShownManager();
  useChosenManager();
  return assistantName();
}

/** `app`, drawn again from the top at a new name, so every text that says it shows it and all that is typed stays. */
export function WithAssistantName({ app }: { app: ComponentType }) {
  useAssistantName();
  return createElement(app);
}
