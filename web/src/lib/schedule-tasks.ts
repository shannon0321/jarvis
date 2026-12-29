import { useSyncExternalStore } from "react";
import { api, credentialOwner, errorText, getToken, subscribeCredentialOwner } from "./api";
import { chosenManager, onManagerChoice, shownManager, stampedHeaders } from "./manager-choice";
import { isResumed } from "./reconnect";
import type { Task } from "./routines";
import { appSocketReady, onHubEvent } from "./store";

const empty = { tasks: null, active: null, error: "" };
let view: { tasks: Task[] | null; active: number | null; error: string } = empty;
let pendingRead: { deleted: Set<string> } | undefined;
const listeners = new Set<() => void>();
let stop: (() => void) | undefined;

function show(tasks: Task[] | null, error = "") {
  // The scheduler switches a task off when its end time comes, or once a one-off has gone out.
  const active = tasks?.filter((task) => task.enabled).length ?? null;
  view = { tasks, active, error };
  listeners.forEach((listener) => listener());
}

/** The current assistant's schedule, shared by the shell and the schedule page. */
export async function reloadScheduleTasks() {
  const token = getToken();
  const owner = credentialOwner();
  const manager = shownManager();
  const mine = { deleted: new Set<string>() };
  pendingRead = mine;
  const current = () => mine === pendingRead && owner === credentialOwner() && manager === shownManager();
  try {
    const { tasks } = await api<{ tasks: Task[] }>("/assistant/tasks", {
      token, tokenOwner: owner, headers: stampedHeaders(chosenManager() ?? undefined), isAuthContextCurrent: current,
    });
    if (current()) show((tasks ?? []).filter((task) => !mine.deleted.has(task.id)));
  } catch (e) {
    if (current()) show(view.tasks, errorText(e));
  } finally {
    if (pendingRead === mine) pendingRead = undefined;
  }
}

/** A push can start a read before DELETE answers. Keep its sibling updates without bringing this ID back. */
export function removeScheduleTask(id: string) {
  pendingRead?.deleted.add(id);
  if (view.tasks) show(view.tasks.filter((task) => task.id !== id));
}

/** Apply a local edit for the current assistant. Reads started before the edit are retired. */
export function updateScheduleTasks(edit: (tasks: Task[] | null) => Task[] | null) {
  const next = edit(view.tasks);
  if (next === view.tasks) return;
  pendingRead = undefined;
  show(next);
}

function follow() {
  let timer: ReturnType<typeof setTimeout> | undefined;
  const changed = () => {
    clearTimeout(timer);
    timer = setTimeout(() => void reloadScheduleTasks(), 300);
  };
  const scopeChanged = () => {
    clearTimeout(timer);
    pendingRead = undefined;
    show(null);
    if (appSocketReady()) void reloadScheduleTasks();
  };
  const off = [
    onHubEvent("hello", (msg) => {
      if (view.tasks === null || !isResumed(msg)) void reloadScheduleTasks();
    }),
    onHubEvent("assistant_schedule", changed),
    onManagerChoice(scopeChanged),
    subscribeCredentialOwner(scopeChanged),
  ];
  if (appSocketReady()) void reloadScheduleTasks();
  return () => {
    off.forEach((unsubscribe) => unsubscribe());
    clearTimeout(timer);
    pendingRead = undefined;
    view = empty;
  };
}

function subscribe(listener: () => void) {
  listeners.add(listener);
  stop ??= follow();
  return () => {
    listeners.delete(listener);
    if (!listeners.size) {
      stop?.();
      stop = undefined;
    }
  };
}

const snapshot = () => view;
const active = () => view.active;

export function useScheduleTasks() {
  return useSyncExternalStore(subscribe, snapshot, snapshot);
}

export function followActiveSchedules(update: (active: number | null) => void) {
  const publish = () => update(active());
  const unsubscribe = subscribe(publish);
  publish();
  return unsubscribe;
}
