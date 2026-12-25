import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError, errorText, HubTimeoutError, READ_TIMEOUT_MS, setToken } from "./api";
import { getState, refresh, refreshTodos, reset } from "./store";

const todo = { id: "t1", title: "Release checklist", created_at: "", updated_at: "", spaces: [] };
const list = (todos = [todo], etag?: string) => Response.json({ todos }, { headers: etag ? { ETag: etag } : {} });
const failure = (status = 503) => Response.json({ error: "Temporarily unavailable" }, { status });
const failureText = (status = 503) => errorText(new ApiError(status, "Temporarily unavailable", {}));
const pendingRead = () => {
  let resolve!: (response: Response) => void;
  const promise = new Promise<Response>((done) => { resolve = done; });
  return { promise, resolve };
};

const read = vi.fn<(init: RequestInit) => Promise<Response>>();
const tags = () => read.mock.calls.map(([init]) => new Headers(init.headers).get("If-None-Match"));
function respond(response: Response) {
  read.mockResolvedValueOnce(response);
  return refreshTodos();
}

beforeEach(() => {
  reset();
  read.mockReset();
  const items = new Map<string, string>();
  vi.stubGlobal("localStorage", {
    getItem: (key: string) => items.get(key) ?? null,
    setItem: (key: string, value: string) => items.set(key, value),
    removeItem: (key: string) => items.delete(key),
  });
  setToken("tok-a");
  vi.stubGlobal("fetch", async (url: string, init: RequestInit) => url.endsWith("/todos") ? read(init) : Response.json({}));
});

afterEach(() => {
  reset();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("to-do reads", () => {
  it("publishes an explained failure before the initial sessions request finishes", async () => {
    vi.useFakeTimers();
    const sessions = pendingRead();
    vi.stubGlobal("fetch", async (url: string) => {
      if (url.endsWith("/sessions")) return sessions.promise;
      return url.endsWith("/todos") ? failure(500) : Response.json({});
    });
    const pending = refresh();
    try {
      await vi.advanceTimersByTimeAsync(0);
      expect(getState()).toMatchObject({
        loaded: false, todos: [], todosLoaded: true, todosSupported: true, spacesSupported: true, todosError: failureText(500),
      });
    } finally {
      sessions.resolve(Response.json({ sessions: [] }));
      await pending;
    }
    expect(getState().todosError).toBe(failureText(500));
  });

  it("explains a timed-out read and clears the error on an empty success", async () => {
    vi.useFakeTimers();
    read.mockImplementationOnce(({ signal }) => new Promise((_resolve, reject) => {
      signal!.addEventListener("abort", () => reject(new DOMException("Aborted", "AbortError")), { once: true });
    }));
    const pending = refreshTodos();
    await vi.advanceTimersByTimeAsync(READ_TIMEOUT_MS);
    await pending;
    expect(getState()).toMatchObject({ todos: [], todosLoaded: true, todosError: errorText(new HubTimeoutError()) });
    await respond(list([]));
    expect(getState()).toMatchObject({ todos: [], todosLoaded: true, todosSupported: true, todosError: null });
  });

  it("clears a transient error and disables unsupported features on a legacy 404", async () => {
    await expect(respond(failure())).resolves.toBeUndefined();
    expect(getState()).toMatchObject({
      todos: [], todosLoaded: true, todosSupported: true, spacesSupported: true, todosError: failureText(),
    });
    await respond(failure(404));
    expect(getState()).toMatchObject({ todos: [], todosLoaded: true, todosSupported: false, spacesSupported: false, todosError: null });
  });

  it.each([404, 503])("ignores an initial HTTP %i failure after a newer successful list", async (status) => {
    const old = pendingRead();
    read.mockReturnValueOnce(old.promise);
    const pending = refresh();
    await respond(list());
    old.resolve(failure(status));
    await pending;
    expect(getState()).toMatchObject({ todos: [todo], todosLoaded: true, todosSupported: true, spacesSupported: true, todosError: null });
  });

  it("does not let an older success erase a newer read error", async () => {
    const old = pendingRead();
    read.mockReturnValueOnce(old.promise);
    const pending = refreshTodos();
    await respond(failure());
    old.resolve(list());
    await pending;
    expect(getState()).toMatchObject({ todos: [], todosLoaded: true, todosError: failureText() });
  });

  it.each([404, 503])("clears errors on reset and ignores a late HTTP %i from the previous login", async (status) => {
    await respond(failure());
    expect(getState().todosError).toBe(failureText());
    const old = pendingRead();
    read.mockReturnValueOnce(old.promise);
    const pending = refreshTodos();
    reset();
    old.resolve(failure(status));
    await pending;
    expect(getState()).toMatchObject({ todos: [], todosLoaded: false, todosSupported: true, spacesSupported: true, todosError: null });
  });
});

describe("the to-do list's validator", () => {
  const first = 'W/"t1-aaa"';
  const second = 'W/"t1-bbb"';

  it("reuses the same rows on 304 and advances the tag with a changed list", async () => {
    await respond(list([todo], first));
    const original = getState().todos;
    expect(original).toEqual([todo]);
    await respond(new Response(null, { status: 304, headers: { ETag: first } }));
    expect(getState().todos).toBe(original);
    expect(getState()).toMatchObject({ todosLoaded: true, todosSupported: true, todosError: null });

    const changed = [todo, { ...todo, id: "t2", title: "Second" }];
    await respond(list(changed, second));
    expect(getState().todos).toEqual(changed);
    await respond(new Response(null, { status: 304, headers: { ETag: second } }));
    expect(tags()).toEqual([null, first, first, second]);
    expect(getState().todos).toEqual(changed);
  });

  it("reads untagged lists in full and drops a validator when the hub stops sending it", async () => {
    await respond(list());
    const edited = { ...todo, title: "Edited" };
    await respond(list([edited]));
    expect(getState().todos).toEqual([edited]);
    await respond(list([todo], first));
    await respond(list([edited]));
    await respond(list([]));
    expect(tags()).toEqual([null, null, null, first, null]);
    expect(getState().todos).toEqual([]);
  });

  it("says a failure only while no list is loaded, and keeps the last list and tag through a later one", async () => {
    await respond(failure());
    expect(getState().todosError).toBe(failureText());
    await respond(list([todo], first));
    expect(getState()).toMatchObject({ todos: [todo], todosLoaded: true, todosSupported: true, todosError: null });
    const previous = getState().todos;
    await respond(failure());
    expect(getState().todos).toBe(previous);
    expect(getState().todosError).toBeNull();
    await respond(new Response(null, { status: 304 }));
    expect(tags()).toEqual([null, null, first, first]);
    expect(getState().todos).toBe(previous);
    expect(getState().todosError).toBeNull();
  });

  it("never sends another login's tag", async () => {
    await respond(list([todo], first));
    setToken("tok-b");
    const other = { ...todo, id: "t9" };
    await respond(list([other], second));
    expect(tags()).toEqual([null, null]);
    expect(getState().todos).toEqual([other]);
  });

  it("forgets the tag on reset even for the same login", async () => {
    await respond(list([todo], first));
    reset();
    await respond(list([todo], first));
    expect(tags()).toEqual([null, null]);
    expect(getState().todos).toEqual([todo]);
  });
});
