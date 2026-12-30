// Owner reads of a shared goal. The Manager decides which moves applied and who acts next.
import { useEffect, useState } from "react";
import { t } from "../i18n";
import { api, ApiError, enc, errorText } from "./api";
import { isRoomTaskSummary } from "./room-talk";
import type { RoomLine, RoomRow, RoomTaskAction, RoomTaskDetail, RoomTaskList, RoomTaskPage, RoomTaskSummary } from "./types";
import { boolean, id, list, oneOf, record, sequence, shape, string } from "./wire-guards";

export const activeCount = (room: RoomRow) => room.active_tasks ?? 0;

/** Prefer unfinished work over a more recent result. Keep the order of sides stable. */
export function currentSteps({ steps }: RoomTaskSummary) {
  const bySide = new Map<string, typeof steps[number]>();
  const active = (state: string) => ["working", "waiting", "blocked"].includes(state);
  for (const step of steps) {
    const old = bySide.get(step.side);
    if (!old || (active(step.state) === active(old.state) ? step.updated_seq > old.updated_seq : active(step.state))) {
      bySide.set(step.side, step);
    }
  }
  return [...bySide.values()];
}

const isPage = shape<RoomTaskPage>({ as_of_seq: sequence, more: boolean, complete: boolean }, { next: sequence });
const isList = list(isRoomTaskSummary);
const publicLink = (url: unknown): url is string => {
  if (!string(url)) return false;
  const link = URL.parse(url);
  return link?.protocol === "https:" && !link.username && !link.password && !link.search && !link.hash;
};
const isMove = shape<RoomTaskAction>({ op: id, room_task_id: id }, {
  answers: id, text: string, if_rev: sequence, if_updated_seq: sequence, title: string, goal: string, acceptance: string,
  to: shape<NonNullable<RoomTaskAction["to"]>>({ side: id, kind: oneOf("assistant", "human") }),
  human_reply: id, step_id: id, step: shape<NonNullable<RoomTaskAction["step"]>>({ step_id: id, version: sequence, public_title: string, state: id }, { local_todo_id: id }),
  links: list(shape<{ label: string; url: string }>({ label: string, url: publicLink })),
});

const isHistory = list((line): line is RoomLine => record(line) && id(line.id) && sequence(line.seq)
  && id(line.kind) && id(line.side) && string(line.at) && (line.assistant === undefined || boolean(line.assistant)) && record(line.body));
export const moveOf = (line: RoomLine) => line.kind === "room_task" && isMove(line.body) ? line.body : undefined;

export function taskError(e: unknown) {
  return e instanceof ApiError && e.code === "room_task_conflict" ? t("rooms-tasks.changed") : errorText(e);
}

type Page = RoomTaskList | RoomTaskDetail;
type Read = { path: string; page?: Page; depth: number; error?: string; loading: boolean; unsupported?: boolean };
type Request = { path: string; depth: number; previous?: Page; rev?: number };

async function nextPage(path: string, detail: boolean, signal: AbortSignal, previous?: Page): Promise<Page> {
  const suffix = !previous ? "" : detail ? `?after=${previous.next}` : `&before=${previous.next}&as_of_seq=${previous.as_of_seq}`;
  const value = await api<unknown>(path + suffix, { signal });
  if (!isPage(value) || (value.more && (value.next === undefined || value.next === previous?.next))) throw new Error(t("lib-api.server_error"));
  if (previous && previous.as_of_seq !== value.as_of_seq) throw new Error(t("rooms-tasks.changed"));
  if (detail && isRoomTaskSummary(value.task) && path.endsWith("/" + enc(value.task.room_task_id)) && isHistory(value.history)) {
    const history = previous && "history" in previous ? previous.history.concat(value.history) : value.history;
    return { ...value, task: value.task, history };
  }
  if (!detail && isList(value.tasks)) {
    const tasks = previous && "tasks" in previous ? previous.tasks.concat(value.tasks) : value.tasks;
    return { ...value, tasks };
  }
  throw new Error(t("lib-api.server_error"));
}

/** Rebuild the pages the reader opened against one revision. Keep them visible until the
 * replacement is complete, so a push cannot collapse history or lose the selected row. */
function usePage(room: RoomRow, query: string, detail: boolean) {
  const path = `/rooms/${enc(room.id)}/tasks${query}`;
  const [read, setRead] = useState<Read>({ path, depth: 1, loading: true });
  const [request, setRequest] = useState<Request>();
  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    const load = async () => {
      const wanted = request?.path === path ? request : undefined;
      const previous = wanted?.rev === room.rev ? wanted.previous : undefined;
      const limit = wanted?.depth ?? 1;
      let depth = previous ? limit : 1;
      let page = await nextPage(path, detail, signal, previous);
      while (!signal.aborted && page.more && depth < limit) {
        page = await nextPage(path, detail, signal, page);
        depth++;
      }
      if (!signal.aborted) setRead({ path, page, depth, loading: false });
    };
    setRead((was) => was.path === path ? { ...was, error: undefined, loading: true } : { path, depth: 1, loading: true });
    void load().catch((e) => {
      if (signal.aborted) return;
      const unsupported = !detail && e instanceof ApiError && e.status === 404;
      setRead((was) => ({ ...was, loading: false, unsupported, error: taskError(e) }));
    });
    return () => controller.abort();
  }, [room.rev, path, detail, request]);
  const page = path === read.path ? read.page : undefined;
  const more = page?.more ? () => setRequest({ path, previous: page, rev: room.rev, depth: read.depth + 1 }) : undefined;
  return { ...read, page, more, refresh: () => setRequest({ path, depth: read.depth }) };
}

function useTaskList(room: RoomRow, filter: "active" | "recent") {
  const { page, ...read } = usePage(room, "?filter=" + filter, false);
  return { ...read, page: page && "tasks" in page ? page : undefined };
}

/** A completed goal can arrive before the live list refreshes, or while that read
 * is failing. Only a newer snapshot of the same goal supersedes a visible row. */
export function useSharedGoals(room: RoomRow) {
  const active = useTaskList(room, "active");
  const recent = useTaskList(room, "recent");
  const live = new Map(active.page?.tasks.map((task) => [task.room_task_id, task]));
  const finished: RoomTaskSummary[] = [];
  for (const task of recent.page?.tasks ?? []) {
    const current = live.get(task.room_task_id);
    if (current && current.updated_seq > task.updated_seq) continue;
    live.delete(task.room_task_id);
    finished.push(task);
  }
  return { active, recent, tasks: [...live.values()], finished };
}

export function useTaskDetail(room: RoomRow, task: string) {
  const { page, ...read } = usePage(room, "/" + enc(task), true);
  return { ...read, page: page && "history" in page ? page : undefined };
}
