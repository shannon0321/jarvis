// Owner reads of a shared goal. The Manager decides which moves applied and who acts next.
import { useEffect, useState } from "react";
import { t } from "../i18n";
import { api, ApiError, enc, errorText } from "./api";
import { isRoomTaskSummary } from "./room-talk";
import type { RoomLine, RoomRow, RoomTaskAction, RoomTaskDetail, RoomTaskList, RoomTaskPage, RoomTaskSummary } from "./types";
import { boolean, id, list, oneOf, record, sequence, shape, string } from "./wire-guards";

export type TaskFilter = "active" | "waiting" | "recent";
export const activeCount = (room: RoomRow) => room.active_tasks ?? 0;
export const waiting = (task: RoomTaskSummary) => ["waiting_peer", "waiting_human", "blocked"].includes(task.state);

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
type Read = { path: string; page?: Page; error?: string; loading: boolean };

/** One request at a time per view. A changed room revision invalidates continuation cursors.
 * Keep the last good page in sight during refresh or a failed read. */
function usePage(room: RoomRow, path: string, detail: boolean) {
  const [read, setRead] = useState<Read>({ path, loading: true });
  const [request, setRequest] = useState<{ previous?: Page; rev?: number; path?: string }>({});
  useEffect(() => {
    const controller = new AbortController();
    const previous = request.rev === room.rev && request.path === path ? request.previous : undefined;
    const cursor = previous?.next;
    const suffix = cursor === undefined ? "" : detail ? `?after=${cursor}` : `&before=${cursor}`;
    setRead((was) => ({ path, page: was.path === path ? was.page : undefined, loading: true }));
    void api<unknown>(`/rooms/${enc(room.id)}/tasks${path}${suffix}`, { signal: controller.signal }).then((value) => {
      if (controller.signal.aborted) return;
      if (!isPage(value) || (value.more && (value.next === undefined || value.next === cursor))) throw new Error(t("lib-api.server_error"));
      if (previous && previous.as_of_seq !== value.as_of_seq) throw new Error(t("rooms-tasks.changed"));
      let page: Page;
      if (detail && isRoomTaskSummary(value.task) && path === "/" + enc(value.task.room_task_id) && isHistory(value.history)) {
        const history = previous && "history" in previous ? previous.history.concat(value.history) : value.history;
        page = { ...value, task: value.task, history };
      } else if (!detail && isList(value.tasks)) {
        const tasks = previous && "tasks" in previous ? previous.tasks.concat(value.tasks) : value.tasks;
        page = { ...value, tasks };
      } else throw new Error(t("lib-api.server_error"));
      setRead({ path, page, loading: false });
    }).catch((e) => {
      if (!controller.signal.aborted) setRead((was) => ({ ...was, loading: false, error: taskError(e) }));
    });
    return () => controller.abort();
  }, [room.id, room.rev, path, detail, request]);
  const more = read.page?.more ? () => setRequest({ path, previous: read.page, rev: room.rev }) : undefined;
  return { ...read, page: path === read.path ? read.page : undefined, more, refresh: () => setRequest({}) };
}

export function useTaskList(room: RoomRow, filter: TaskFilter) {
  const { page, ...read } = usePage(room, "?filter=" + filter, false);
  return { ...read, page: page && "tasks" in page ? page : undefined };
}

export function useTaskDetail(room: RoomRow, task: string) {
  const { page, ...read } = usePage(room, "/" + enc(task), true);
  return { ...read, page: page && "history" in page ? page : undefined };
}
