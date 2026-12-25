// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { getState } from "../../lib/store";
import { AddComputer } from "./AddComputer";
import { chooseManager, resetManagerChoice } from "../../lib/manager-choice";
import { loadRoster, type ManagerList, resetRoster, setRoster } from "../../lib/managers";
import { isolateBlock } from "../../test-support/shared-suite";

// api() reads the token from localStorage, which this jsdom has none of
vi.hoisted(() => {
  const kept = new Map<string, string>();
  const g = globalThis as unknown as { localStorage: Pick<Storage, "getItem" | "setItem" | "removeItem"> };
  g.localStorage = { getItem: (k: string) => kept.get(k) ?? null, setItem: (k: string, v: string) => void kept.set(k, v), removeItem: (k: string) => void kept.delete(k) };
});
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

// Machines › Add computer (docs/assistant/onboarding.md 7.2 #11): the name and system go to pair-codes' add, the system's instructions show,
// the dialog waits for the computer and then asks whether it is yours on the same screen.
describe("basics", () => {
  isolateBlock();

  const PAIR = "persona://link?url=https%3A%2F%2Fhub.example.com&token=jp_x&machine=home";

  const json = (v: unknown, status = 200) => new Response(JSON.stringify(v), { status, headers: { "Content-Type": "application/json" } });

  let posts: { path: string; body: unknown }[] = [];

  let refuse = "";

  let machine: Record<string, unknown> | null = null;

  let reads = 0;

   // GET /machines
  let visibility: DocumentVisibilityState = "visible";

  function hub(input: RequestInfo | URL, init?: RequestInit): Promise<Response> {
    const path = String(input).split("?")[0]!.replace(/^.*\/api\/v1/, "");
    if (init?.method === "POST") posts.push({ path, body: init.body ? JSON.parse(String(init.body)) : undefined });
    if (path === "/auth/pair-codes") {
      if (refuse) return Promise.resolve(json({ error: "refused", code: refuse }, 409));
      machine = { id: "home", name: "家里的服务器", online: false, trust: "pending", error_code: "never_connected" };
      return Promise.resolve(
        json({
          token: "jp_x",
          expires_at: new Date(Date.now() + 600_000).toISOString(),
          pair_url: PAIR,
          machine: "home",
          name: "家里的服务器",
          trust: "pending",
          added: true,
          command: `persona-link pair '${PAIR}'`,
          install: { linux: `curl -fsSL https://example.com/install.sh | sh -s -- --node --pair '${PAIR}'` },
        }),
      );
    }
    if (path === "/machines") return (reads++, Promise.resolve(json({ machines: machine ? [machine] : [] })));
    if (path === "/machines/home/confirm") {
      machine = { ...machine, trust: undefined };
      return Promise.resolve(json({ ok: true }));
    }
    if (/^\/machines\/[abc]\/reject$/.test(path)) return Promise.resolve(json({ ok: true })); // the ones in the way
    if (path === "/machines/home/reject") {
      machine = null;
      return Promise.resolve(json({ ok: true }));
    }
    return Promise.resolve(json({ error: "not found" }, 404));
  }

  let host: HTMLDivElement;

  let root: Root;

  const text = () => document.body.textContent ?? "";

  const button = (label: string) => [...document.querySelectorAll("button")].find((b) => b.textContent?.trim() === label);

  const click = async (label: string) => {
    const b = button(label);
    if (!b) throw new Error(`no button ${label}: ${text()}`);
    await act(async () => b.click());
  };

  const type = async (value: string) => {
    const input = document.querySelector("input")!;
    const set = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!;
    await act(async () => {
      set.call(input, value);
      input.dispatchEvent(new Event("input", { bubbles: true }));
    });
  };

  // The dialog polls GET /machines every 3 s while it waits.
  const poll = async () => {
    await act(async () => { vi.advanceTimersByTime(3100); });
  };

  const show = async (v: DocumentVisibilityState) => {
    visibility = v;
    await act(async () => { document.dispatchEvent(new Event("visibilitychange")); });
  };

  beforeEach(() => {
    vi.useFakeTimers({ toFake: ["setInterval", "clearInterval"] });
    posts = [];
    refuse = "";
    machine = null;
    reads = 0;
    visibility = "visible";
    Object.defineProperty(document, "visibilityState", { configurable: true, get: () => visibility });
    localStorage.removeItem("persona.addComputer.os.home");
    vi.stubGlobal("fetch", vi.fn(hub));
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    Reflect.deleteProperty(document, "visibilityState");
    vi.unstubAllGlobals();
    vi.useRealTimers();
  });

  async function startLinux() {
    await act(async () => root.render(<AddComputer open onClose={() => {}} />));
    await click("Linux");
    await type("  家里的服务器 ");
    await click("下一步");
  }

  describe("AddComputer", () => {
    it("adds a Linux computer, shows its one line, and confirms it once it is online", async () => {
      await startLinux();
      expect(posts[0]).toEqual({ path: "/auth/pair-codes", body: { add: { name: "家里的服务器", os: "linux" } } });
      expect(text()).toContain("curl -fsSL https://example.com/install.sh");
      expect(text()).toContain("等「家里的服务器」连上来");

      await poll(); // still offline
      expect(text()).toContain("等「家里的服务器」连上来");

      machine = { ...machine, online: true, os: "linux", hostname: "home" };
      await poll();
      expect(text()).toContain("有一台电脑想加入：家里的服务器，是你的吗？");

      await click("是我的电脑");
      expect(posts.at(-1)).toEqual({ path: "/machines/home/confirm", body: undefined });
      expect(text()).toContain("已添加：家里的服务器");
    });

    it("stops asking for the computer while the tab is hidden and asks once right away on coming back", async () => {
      await startLinux();
      expect(reads).toBe(0); // the code was just made: the first read waits one period
      await show("hidden");
      await poll();
      await poll();
      await poll();
      expect(reads).toBe(0);
      machine = { ...machine, online: true };
      await show("visible");
      expect(reads).toBe(1);
      expect(text()).toContain("有一台电脑想加入：家里的服务器，是你的吗？");
    });

    it("removes it when it is not yours", async () => {
      await startLinux();
      machine = { ...machine, online: true };
      await poll();
      await click("不是，删掉");
      expect(posts.at(-1)?.path).toBe("/machines/home/reject");
      expect(text()).toContain("已删掉「家里的服务器」");
    });

    it("confirming one that is not online: remove it, or a new link (first choice only if it never connected)", async () => {
      const saved = { machines: getState().machines, features: getState().features };
      const asleep = { id: "home", name: "家里的服务器", online: false, trust: "pending" };
      Object.assign(getState(), { features: ["machines_add", "machine_trust"], machines: [asleep] });
      try {
        await act(async () => root.render(<AddComputer open onClose={() => {}} confirm={{ id: "home", name: "家里的服务器" }} />));
        expect(document.querySelector('[data-stage="offline"]')).not.toBeNull();
        // only asleep: a new link (it revokes the old pairing) is not the first choice
        expect(button("重新出链接")?.className).toBe(button("删掉")?.className);
        Object.assign(getState(), { machines: [{ ...asleep, error_code: "never_connected" }] });
        await act(async () => root.render(<AddComputer open onClose={() => {}} confirm={{ id: "home", name: "家里的服务器" }} />));
        expect(button("重新出链接")?.className).not.toBe(button("删掉")?.className);
        await click("删掉");
        expect(posts.at(-1)?.path).toBe("/machines/home/reject");
        expect(text()).toContain("已删掉「家里的服务器」");
      } finally {
        Object.assign(getState(), saved);
      }
    });

    it("gives a Mac the pairing link and Persona Link setup instructions", async () => {
      await act(async () => root.render(<AddComputer open onClose={() => {}} />));
      await type("我的 MacBook");
      await click("下一步");
      expect(posts[0]?.body).toEqual({ add: { name: "我的 MacBook", os: "mac" } });
      expect(button("复制配对链接")).toBeTruthy();
      expect(text()).toContain("要自己从源码编译");
      expect(text()).not.toContain("curl");
    });

    it("says in words why the hub refused", async () => {
      refuse = "tls_required";
      await act(async () => root.render(<AddComputer open onClose={() => {}} />));
      await type("我的 MacBook");
      await click("下一步");
      expect(text()).toContain("hub 还没打开安全连接");
      expect(button("下一步")).toBeTruthy(); // still on the form, to try again
    });

    it("says the computers in the way never connected (not 等你确认) and removes one in place", async () => {
      refuse = "too_many_pending";
      const waiting = ["a", "b", "c"].map((id) => ({ id, name: `电脑 ${id}`, online: false, trust: "pending" as const, error_code: "never_connected" }));
      Object.assign(getState(), { machines: waiting });
      try {
        await act(async () => root.render(<AddComputer open onClose={() => {}} />));
        await type("我的 MacBook");
        await click("下一步");
        const box = document.querySelector("[data-too-many]");
        expect(box?.textContent).toContain("都还没连上来过");
        expect(box?.textContent).not.toContain("等你确认");
        expect(box?.textContent).toContain("电脑 a");
        const remove = [...box!.querySelectorAll("button")].find((b) => b.textContent?.trim() === "删掉")!;
        await act(async () => remove.click());
        expect(posts.at(-1)?.path).toBe("/machines/a/reject");
        expect(document.querySelector("[data-too-many]")).toBeNull(); // back to the form, "Next" tries again
        expect(document.querySelector('[role="alert"]')).toBeNull();
        expect(button("下一步")).toBeTruthy();
      } finally {
        Object.assign(getState(), { machines: [] });
      }
    });

    it("gives a Linux computer added before its one line again, from the system remembered when it was added", async () => {
      await startLinux();
      act(() => root.unmount());
      root = createRoot(host);
      posts = [];
      await act(async () => root.render(<AddComputer open onClose={() => {}} again={{ id: "home", name: "家里的服务器" }} />));
      expect(posts[0]).toEqual({ path: "/auth/pair-codes", body: { machine: "home" } });
      expect(text()).toContain("curl -fsSL https://example.com/install.sh");
    });

    it("lets the user pick the system of a computer added elsewhere before", async () => {
      await act(async () => root.render(<AddComputer open onClose={() => {}} again={{ id: "home", name: "家里的服务器" }} />));
      expect(posts).toEqual([{ path: "/auth/pair-codes", body: { machine: "home" } }]);
      expect(button("复制配对链接")).toBeTruthy(); // nothing known: Mac
      await click("Linux");
      expect(text()).toContain("curl -fsSL https://example.com/install.sh");
      await click("Windows");
      expect(text()).toContain("persona-link.exe install");
    });

    it("drops a reply to a request made before the dialog closed", async () => {
      let release: (r: Response) => void = () => {};
      vi.stubGlobal(
        "fetch",
        vi.fn((input: RequestInfo | URL, init?: RequestInit) =>
          String(input).includes("/auth/pair-codes") && posts.length === 0
            ? (posts.push({ path: "/auth/pair-codes", body: "late" }), new Promise<Response>((r) => (release = r)))
            : hub(input, init),
        ),
      );
      await act(async () => root.render(<AddComputer open onClose={() => {}} again={{ id: "old", name: "旧电脑" }} />));
      await act(async () => root.render(<AddComputer open={false} onClose={() => {}} />));
      await act(async () => root.render(<AddComputer open onClose={() => {}} />));
      await act(async () => release(json({ token: "jp_old", expires_at: new Date(Date.now() + 600_000).toISOString(), pair_url: "persona://old", machine: "old", name: "旧电脑" })));
      expect(button("下一步")).toBeTruthy(); // still the new dialog's form
      expect(text()).not.toContain("旧电脑");
    });
  });
});

// Add computer with several assistants (AGENTS/protocol/protocol.md "Computer pairing
// codes"): the new computer is the current assistant's (its real id in add.manager, once the roster said which), the
// waiting screen says where it went when that is another (or the hub didn't say: one from before add.manager), an
// offline current assistant takes none, and the computers in the way of a new one are every assistant's.
describe("managers", () => {
  isolateBlock();

  const ROSTER: ManagerList = {
    default: "assistant",
    managers: [
      { id: "assistant", name: "Persona", online: true },
      { id: "m-work", name: "Work", online: true },
      { id: "m-home", name: "Home", online: false, last_seen: new Date(Date.now() - 3_600_000).toISOString() },
    ],
  };

  const json = (v: unknown, status = 200) => new Response(JSON.stringify(v), { status, headers: { "Content-Type": "application/json" } });

  let posts: { path: string; body: { add?: Record<string, unknown>; machine?: string } }[] = [];

  // what the hub says the new computer's manager is: the one asked (a hub with add.manager), another, or none (one from before it)
  let answer: (asked: string | undefined) => string | undefined;

  let refuse = "";

  let refuseStatus = 404;

  // what GET /managers does: never answers (the tests put the roster in place), or fails with this status
  let rosterStatus = 0;

  function hub(input: RequestInfo | URL, init?: RequestInit): Promise<Response> {
    const path = String(input).split("?")[0]!.replace(/^.*\/api\/v1/, "");
    if (path === "/managers") return rosterStatus ? Promise.resolve(json({ error: "unavailable" }, rosterStatus)) : new Promise(() => {});
    if (init?.method === "POST") posts.push({ path, body: init.body ? JSON.parse(String(init.body)) : {} });
    if (path === "/auth/pair-codes") {
      if (refuse) return Promise.resolve(json({ error: "That assistant isn't on this hub any more", code: refuse }, refuseStatus));
      const asked = posts.at(-1)?.body.add?.manager as string | undefined;
      const manager = answer(asked);
      return Promise.resolve(json({
        token: "jp_x", expires_at: new Date(Date.now() + 600_000).toISOString(), pair_url: "persona://link?machine=new", machine: "new", name: "New one",
        trust: "pending", added: true, ...(manager ? { manager } : {}),
      }));
    }
    if (path === "/machines") return Promise.resolve(json({ machines: [] }));
    return Promise.resolve(json({ error: "not found" }, 404));
  }

  let host: HTMLDivElement;

  let root: Root;

  const text = () => document.body.textContent ?? "";

  const button = (label: string) => [...document.querySelectorAll("button")].find((b) => b.textContent?.trim() === label);

  const type = async (value: string) => {
    const input = document.querySelector("input")!;
    const set = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!;
    await act(async () => {
      set.call(input, value);
      input.dispatchEvent(new Event("input", { bubbles: true }));
    });
  };

  const add = async () => {
    await act(async () => root.render(<AddComputer open onClose={() => {}} />));
    await type("New one");
    await act(async () => button("下一步")!.click());
  };

  const note = () => document.querySelector<HTMLElement>("[data-added-under]");

  beforeEach(() => {
    vi.useFakeTimers({ toFake: ["setInterval", "clearInterval"] });
    posts = [];
    refuse = "";
    refuseStatus = 404;
    rosterStatus = 0;
    answer = (asked) => asked;
    resetManagerChoice();
    resetRoster();
    setRoster(ROSTER);
    vi.stubGlobal("fetch", vi.fn(hub));
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    resetRoster();
    resetManagerChoice();
    Object.assign(getState(), { machines: [] });
    vi.unstubAllGlobals();
    vi.useRealTimers();
  });

  describe("Add computer for the current assistant", () => {
    it("names the current assistant in add.manager, and says nothing when the computer went there", async () => {
      act(() => chooseManager("m-work"));
      await add();
      expect(posts[0]).toEqual({ path: "/auth/pair-codes", body: { add: { name: "New one", os: "mac", manager: "m-work" } } });
      expect(document.querySelector('[data-stage="waiting"]')).not.toBeNull();
      expect(note()).toBeNull();
    });

    it("says where the computer went when the hub put it under another assistant", async () => {
      act(() => chooseManager("m-work"));
      answer = () => "assistant";
      await add();
      expect(note()?.dataset.addedUnder).toBe("assistant");
      expect(note()?.textContent).toBe("这台电脑加到了「Persona」名下。");
    });

    it("says a hub from before add.manager put the new computer under its own assistant", async () => {
      act(() => chooseManager("m-work"));
      answer = () => undefined;
      await add();
      expect(note()?.textContent).toBe("这台电脑加到了「Persona」名下。");
    });

    it("names no manager on a new code for a computer added before", async () => {
      act(() => chooseManager("m-work"));
      await act(async () => root.render(<AddComputer open onClose={() => {}} again={{ id: "old", name: "Old one" }} />));
      expect(posts[0].body).toEqual({ machine: "old" });
      expect(note()).toBeNull();
    });

    it("adds nothing to an offline current assistant, and says why", async () => {
      act(() => chooseManager("m-home"));
      await act(async () => root.render(<AddComputer open onClose={() => {}} />));
      expect(text()).toContain("「Home」离线，暂时不能给它添加电脑。");
      expect(button("下一步")).toBeUndefined();
      expect(document.querySelector("input")).toBeNull();
      expect(posts).toEqual([]);
    });

    it("waits for the roster before adding: no request goes with a placeholder id", async () => {
      resetRoster();
      resetManagerChoice();
      await act(async () => root.render(<AddComputer open onClose={() => {}} />));
      await type("New one");
      expect(button("下一步")?.disabled).toBe(true);
      await act(async () => button("下一步")!.click());
      expect(posts).toEqual([]);
      await act(async () => setRoster(ROSTER));
      expect(button("下一步")?.disabled).toBe(false);
      await act(async () => button("下一步")!.click());
      expect(posts[0].body.add?.manager).toBe("assistant");
    });

    it.each([
      [404, "no_manager"],
      [409, "installing"],
      [503, "assistant_offline"],
      [503, "owners_unknown"],
    ])("shows the hub's own words for %s %s", async (status, code) => {
      act(() => chooseManager("m-work"));
      refuse = code;
      refuseStatus = status;
      await add();
      const said = "That assistant isn't on this hub any more";
      const shown = [...document.querySelectorAll("*")].filter((n) => n.children.length === 0 && n.textContent === said);
      expect(shown.length).toBeGreaterThan(0);
    });

    it("adds to the kept pick when the roster can't be read, and says nothing is wrong", async () => {
      resetRoster();
      act(() => chooseManager("m-work"));
      rosterStatus = 503;
      await act(async () => void (await loadRoster()));
      await add();
      expect(posts[0]).toEqual({ path: "/auth/pair-codes", body: { add: { name: "New one", os: "mac", manager: "m-work" } } });
    });

    it("sends exactly the request it always did to a hub with no roster, and says nothing", async () => {
      resetRoster();
      rosterStatus = 404;
      await act(async () => void (await loadRoster()));
      answer = () => undefined;
      await add();
      expect(posts[0]).toEqual({ path: "/auth/pair-codes", body: { add: { name: "New one", os: "mac" } } });
      expect(note()).toBeNull();
    });

    it("names the only assistant, and says nothing when an old hub's reply has no manager", async () => {
      resetRoster();
      setRoster({ default: "assistant", managers: [{ id: "assistant", name: "Persona", online: true }] });
      answer = () => undefined;
      await add();
      expect(posts[0].body.add?.manager).toBe("assistant");
      expect(note()).toBeNull();
    });

    it("lists every assistant's computers waiting to be confirmed when the hub's limit is reached", async () => {
      act(() => chooseManager("m-work"));
      refuse = "too_many_pending";
      const waiting = [["a", "assistant"], ["b", "m-work"], ["c", "m-home"]].map(([id, manager]) => ({ id, name: `Computer ${id}`, manager, online: false, trust: "pending" as const, error_code: "never_connected" }));
      Object.assign(getState(), { machines: waiting });
      await add();
      const box = document.querySelector("[data-too-many]");
      expect(box?.textContent).toContain("Computer a");
      expect(box?.textContent).toContain("Computer b");
      expect(box?.textContent).toContain("Computer c");
    });
  });
});
