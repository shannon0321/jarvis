import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { apiBlob, credentialOwner, getToken } from "../../lib/api";
import { defaultManager, MANAGER_HEADER } from "../../lib/manager-choice";
import type { Todo, TodoImage } from "../../lib/todos";

const TODO_IMAGE_LIMIT = 50;
const TODO_IMAGE_PARALLEL = 3;

type TodoImageEntry = {
  id: string;
  path: string;
  state: "queued" | "reading" | "ready" | "failed";
  url?: string;
};
type TodoImageBook = {
  scope: string;
  owner: string;
  manager: string;
  token: string;
  ac: AbortController;
  entries: Map<string, TodoImageEntry>;
  queue: TodoImageEntry[];
  running: number;
};

/** Only the owning manager's own media route is safe to turn back into apiBlob's path form. */
function storedTodoImagePath(todoId: string, image: TodoImage): string | undefined {
  const expected = `/api/v1/todos/${encodeURIComponent(todoId)}/images/${encodeURIComponent(image.id)}`;
  return image.url === expected ? image.url.slice("/api/v1".length) : undefined;
}

/** Read each listed private image once, at most three at a time. A refresh reconciles metadata without replacing
 *  unchanged object URLs; a credential, manager or to-do change retires the whole book and every late answer. */
export function useStoredTodoImages(todo: Todo, owner: string) {
  const manager = todo.manager ?? defaultManager();
  const scope = `${owner}/${manager}/${todo.id}`;
  const images = useMemo(() => (todo.images ?? []).slice(0, TODO_IMAGE_LIMIT).filter((image) => storedTodoImagePath(todo.id, image)), [todo.id, todo.images]);
  const book = useRef<TodoImageBook | null>(null);
  const [, setRevision] = useState(0);
  const redraw = useCallback(() => setRevision((n) => n + 1), []);
  const drop = useCallback(() => {
    const b = book.current;
    if (!b) return;
    b.ac.abort();
    b.entries.forEach((entry) => { if (entry.url) URL.revokeObjectURL(entry.url); });
    book.current = null;
  }, []);
  const pump = useCallback((b: TodoImageBook) => {
    while (b.running < TODO_IMAGE_PARALLEL && b.queue.length) {
      const entry = b.queue.shift()!;
      if (b.entries.get(entry.id) !== entry || entry.state !== "queued") continue;
      entry.state = "reading";
      b.running++;
      apiBlob(entry.path, {
        signal: b.ac.signal,
        token: b.token,
        tokenOwner: b.owner,
        isAuthContextCurrent: () => book.current === b && credentialOwner() === b.owner,
        headers: { [MANAGER_HEADER]: b.manager },
      }).then((blob) => {
        if (book.current !== b || b.ac.signal.aborted || b.entries.get(entry.id) !== entry || entry.state !== "reading" || credentialOwner() !== b.owner) return;
        entry.url = URL.createObjectURL(blob);
        entry.state = "ready";
        redraw();
      }).catch(() => {
        if (book.current !== b || b.ac.signal.aborted || b.entries.get(entry.id) !== entry || entry.state !== "reading" || credentialOwner() !== b.owner) return;
        entry.state = "failed";
        redraw();
      }).finally(() => {
        b.running--;
        if (book.current === b) pump(b);
      });
    }
  }, [redraw]);

  useEffect(() => {
    let b = book.current;
    let changed = false;
    if (!b || b.scope !== scope) {
      drop();
      b = { scope, owner, manager, token: getToken(), ac: new AbortController(), entries: new Map(), queue: [], running: 0 };
      book.current = b;
      changed = true;
    }
    const wanted = new Map(images.map((image) => [image.id, storedTodoImagePath(todo.id, image)!] as const));
    b.entries.forEach((entry, id) => {
      if (wanted.get(id) === entry.path) return;
      if (entry.url) URL.revokeObjectURL(entry.url);
      b.entries.delete(id);
      changed = true;
    });
    b.queue = b.queue.filter((entry) => b.entries.get(entry.id) === entry);
    for (const [id, path] of wanted) {
      if (b.entries.has(id)) continue;
      const entry: TodoImageEntry = { id, path, state: "queued" };
      b.entries.set(id, entry);
      b.queue.push(entry);
      changed = true;
    }
    pump(b);
    if (changed) redraw();
  }, [scope, owner, manager, todo.id, images, drop, pump, redraw]);
  useEffect(() => () => drop(), [drop]);

  const retry = useCallback((id: string) => {
    const b = book.current;
    const entry = b?.scope === scope ? b.entries.get(id) : undefined;
    if (!b || !entry || entry.state !== "failed") return;
    entry.state = "queued";
    b.queue.push(entry);
    redraw();
    pump(b);
  }, [scope, pump, redraw]);
  return { images, entries: book.current?.scope === scope ? book.current.entries : undefined, retry };
}
