// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { blankTask, type Run, type Task, TASK_AGENT_TARGET_FEATURE, TASK_PUSH_FEATURE, withRepeat } from "../../lib/routines";
import { getState } from "../../lib/store";
import { Toasts } from "../../ui/atoms";
import { RunLine, TaskEditor } from "./TaskEditor";
import { Routines } from "./Routines";
import { chooseManager, MANAGER_HEADER, resetManagerChoice, setRosterDefault } from "../../lib/manager-choice";
import { loadPages } from "../../lib/lazy-page";
import { t } from "../../i18n";
import { isolateBlock } from "../../test-support/shared-suite";
import { pressClose, pressEscape, pressOutside } from "../../test-support/stray-close";

const mediaStub = await vi.hoisted(async () => (await import("../../test-support/shared-suite")).installMediaStub());
const basicsStubs = vi.hoisted(() => ({}) as Record<string, unknown>);
vi.hoisted(() => {
  basicsStubs.matchMedia = () => ({ matches: false, addEventListener() {}, removeEventListener() {} });
});
const agentStubs = vi.hoisted(() => ({}) as Record<string, unknown>);
vi.hoisted(() => {
  agentStubs.matchMedia = () => ({ matches: false, addEventListener() {}, removeEventListener() {} });
});
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

// The scheduled task editor's words: a new task says what is missing only once the user has changed something, its
// time hints name the time zone the hub reads them in (as the list's footer does), and its hints use everyday words
// and the permission option's real name.
describe("basics", () => {
  isolateBlock();

  beforeAll(() => {
    mediaStub.use = basicsStubs.matchMedia as typeof mediaStub.use;
    return () => { mediaStub.use = mediaStub.none; };
  });

  const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });

  let host: HTMLDivElement;

  let root: Root;

  const assistantBefore = getState().assistant;

  beforeEach(() => {
    vi.stubGlobal("fetch", vi.fn(() => Promise.resolve(json({ error: "not found" }, 404))));
    Object.assign(getState(), { assistant: { machine_id: "server", timezone: "Europe/Paris", conversations: [] } });
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    Object.assign(getState(), { assistant: assistantBefore });
    vi.unstubAllGlobals();
  });

  const open = (task: Task) => act(async () => root.render(<><TaskEditor task={task} onClose={() => {}} onSaved={() => {}} onDeleted={() => {}} /><Toasts /></>));

  const dialog = () => document.querySelector<HTMLElement>('[role="dialog"]')!;

  const button = (text: string) => [...dialog().parentElement!.querySelectorAll("button")].find((b) => b.textContent === text)!;

  const add = () => button("添加");

  const title = () => dialog().querySelector<HTMLInputElement>("input:not([type])")!;

  const stateNote = () => dialog().querySelector<HTMLTextAreaElement>("details textarea")!;

  const type = (el: HTMLInputElement | HTMLTextAreaElement, value: string) => act(() => {
    const proto = el instanceof HTMLTextAreaElement ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
    Object.getOwnPropertyDescriptor(proto, "value")!.set!.call(el, value);
    el.dispatchEvent(new Event("input", { bubbles: true }));
  });

  describe("the scheduled task editor", () => {
    it("opens a blank task with a grey Add and no error, and says what is missing once something changed", async () => {
      await open(blankTask());
      expect(add().disabled).toBe(true);
      expect(document.body.textContent).not.toContain("要有标题");

      type(dialog().querySelector("textarea")!, "看看今天的日程");
      expect(document.body.textContent).toContain("要有标题");
      expect(add().disabled).toBe(true);

      type(dialog().querySelector<HTMLInputElement>("input:not([type])")!, "早报");
      expect(document.body.textContent).not.toContain("要有标题");
      expect(add().disabled).toBe(false);
    });

    it("closes on a press outside or Escape as it opened, and keeps the prompt once one was typed", async () => {
      const close = vi.fn();
      const stray = () => { close.mockClear(); pressOutside(); pressEscape(); return close.mock.calls.length; };
      await act(async () => root.render(<TaskEditor task={blankTask()} onClose={close} onSaved={() => {}} onDeleted={() => {}} />));
      expect(stray()).toBe(2);
      type(title(), "早报");
      expect(stray()).toBe(0);
      expect(title().value).toBe("早报");
      pressClose(t("ui-atoms.close"));
      expect(close).toHaveBeenCalledOnce();

      act(() => root.unmount());
      root = createRoot(host);
      await act(async () => root.render(<TaskEditor task={{ ...blankTask(), id: "t1", title: "早报", prompt: "看看今天的日程" }} onClose={close} onSaved={() => {}} onDeleted={() => {}} />));
      type(title(), "晚报");
      expect(stray()).toBe(0);
      type(title(), "早报"); // back to what is saved: nothing to lose
      expect(stray()).toBe(2);
    });

    it("lets a year be typed digit by digit in a date, and takes no half-typed one for an end", async () => {
      const date = () => dialog().querySelector<HTMLInputElement>('input[type="datetime-local"]')!;
      await open({ ...withRepeat(blankTask(), "once", new Date()), prompt: "给银行打电话" });
      for (const text of ["0002-12-24T09:30", "0020-12-24T09:30", "0202-12-24T09:30", "2099-12-24T09:30"]) {
        type(date(), text);
        expect(date().value).toBe(text);
        expect(add().disabled).toBe(text !== "2099-12-24T09:30");
      }

      act(() => root.unmount());
      root = createRoot(host);
      await open({ ...blankTask(), title: "早报", prompt: "看看今天的日程" });
      expect(add().disabled).toBe(false);
      type(date(), "0202-12-24T09:30");
      expect(date().value).toBe("0202-12-24T09:30");
      expect(add().disabled).toBe(true);
      expect(dialog().textContent).toContain(t("lib-routines.error_until"));
      type(date(), "2099-12-24T09:30");
      expect(add().disabled).toBe(false);
      act(() => button(t("assistant-taskeditor.until_clear")).click());
      expect(date().value).toBe("");
      expect(add().disabled).toBe(false);
    });

    it("opens the conversation of the run a line, the last result or the task's own chat names", async () => {
      const task: Task = { ...blankTask(), id: "t1", title: "早报", prompt: "看看今天的日程", run_machine_id: "box", run_session_id: "own", last_session_id: "earlier" };
      const run = { kind: "routine", ref_id: "t1", title: "早报", due: "", status: "ok", machine_id: "box" };
      vi.stubGlobal("fetch", vi.fn((input: RequestInfo | URL) => Promise.resolve(String(input).includes("/assistant/runs")
        ? json({ runs: [{ ...run, id: "r2", at: "2026-11-05T09:00:00Z", session_id: "own" }, { ...run, id: "r1", at: "2026-11-04T09:00:00Z", session_id: "earlier", machine_id: "laptop" }] })
        : json({ error: "not found" }, 404))));
      const at = async (press: () => HTMLElement) => {
        window.history.replaceState(null, "", "/routines");
        await open(task);
        act(() => press().click());
        return location.pathname;
      };
      const lines = () => [...dialog().querySelectorAll<HTMLButtonElement>(`button[title="${t("assistant-taskeditor.open_run")}"]`)];
      expect(await at(() => lines()[0])).toBe("/s/box/own");
      expect(await at(() => lines()[1])).toBe("/s/laptop/earlier");
      expect(await at(() => button(t("assistant-taskeditor.view_last")))).toBe("/s/laptop/earlier");
      expect(await at(() => button(t("assistant-taskeditor.same_chat")))).toBe("/s/box/own");
    });

    it("says why a run did not go on where the one before it did, by the reason the hub recorded", () => {
      const run: Run = { id: "r1", kind: "routine", ref_id: "t1", title: "早报", due: "", at: "2026-11-05T09:00:00Z", status: "ok", conversation: "new", execution: { machine_id: "box", launcher: "agy" } };
      const said = (conversation_reason?: string) => {
        act(() => root.render(<RunLine run={{ ...run, conversation_reason }} now={new Date("2026-11-05T10:00:00Z")} />));
        return host.querySelector("details p")!.textContent;
      };
      const started = t("assistant-taskeditor.conversation_new");
      for (const reason of ["context_full", "execution_changed", "legacy_context", "source_unavailable", "conversation_gone"]) {
        expect(said(reason)).toBe(`${started} · ${t(`assistant-taskeditor.reason_${reason}`)}`);
      }
      expect(said("context_full")).toContain("上下文已用满");
      expect(said("context_full")).not.toContain("不兼容");
      expect(said("a_reason_of_a_newer_hub")).toBe(started);
      expect(said()).toBe(started);
    });

    it("names the hub's time zone for a daily time and a cron expression, not 'your time zone'", async () => {
      await open(blankTask());
      expect(dialog().textContent).toContain("按 Europe/Paris 时区");
      expect(dialog().textContent).not.toContain("你所在的时区");

      act(() => root.unmount());
      root = createRoot(host);
      await open(withRepeat(blankTask(), "cron", new Date()));
      expect(dialog().textContent).toContain("按 Europe/Paris 时区计算");
      expect(dialog().textContent).not.toContain("你的时区");
    });

    it("says 'your time zone' only when the hub doesn't name one", async () => {
      Object.assign(getState(), { assistant: { machine_id: "server", conversations: [] } });
      await open(blankTask());
      expect(dialog().textContent).toContain("按你所在的时区");
    });

    it("hints in everyday words, naming the permission option as the menu above it does", async () => {
      await open(blankTask());
      const text = dialog().textContent ?? "";
      expect(text).not.toContain("schedule_followup");
      const options = [...dialog().querySelectorAll("option")].map((o) => o.textContent);
      expect(options).toContain("自动审批");
      expect(text).toContain("可以选「自动审批」");
      expect(text).not.toContain("「自动」");
    });

    const taskWithNote = (): Task => ({
      ...blankTask(), id: "scheduled", title: "早报", prompt: "看看今天的日程",
      state_note: { text: "older note", revision: 1, updated_at: "2026-11-14T12:00:00Z" },
    });

    it("keeps a run's newer note when saving other fields after a failed Run now", async () => {
      const task = taskWithNote();
      const newerNote = { text: "newer note", revision: 2, updated_at: "2026-11-14T13:00:00Z" };
      const puts: Record<string, unknown>[] = [];
      vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
        const path = new URL(String(input), "http://localhost").pathname;
        if (path.endsWith("/tasks/scheduled") && init?.method === "PUT") {
          const body = JSON.parse(String(init.body));
          puts.push(body);
          return json({ task: { ...task, title: body.title, state_note: newerNote } });
        }
        if (path.endsWith("/tasks/scheduled/run")) return json({ error: "Already running" }, 409);
        return json({ error: "not found" }, 404);
      }));

      await open(task);
      type(title(), "新早报");
      await act(async () => button("立即运行").click());
      expect(stateNote().value).toBe("newer note");
      type(title(), "工作日早报");
      await act(async () => button("保存").click());

      expect(puts.map((body) => body.title)).toEqual(["新早报", "工作日早报"]);
      for (const body of puts) {
        expect(body).not.toHaveProperty("state_text");
        expect(body).not.toHaveProperty("state_revision");
      }
    });

    it("keeps edits made during a pending save and takes the returned state note", async () => {
      const task = { ...taskWithNote(), model_revision: 1 };
      const newerNote = { text: "newer note", revision: 2, updated_at: "2026-11-14T13:00:00Z" };
      const puts: Record<string, unknown>[] = [];
      let answer!: (response: Response) => void;
      vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
        const path = new URL(String(input), "http://localhost").pathname;
        if (path.endsWith("/tasks/scheduled") && init?.method === "PUT") {
          const body = JSON.parse(String(init.body));
          puts.push(body);
          if (puts.length === 1) return new Promise<Response>((resolve) => { answer = resolve; });
          return json({ task: { ...task, title: body.title, model_revision: 2, state_note: newerNote } });
        }
        if (path.endsWith("/tasks/scheduled/run")) return json({ error: "Already running" }, 409);
        return json({ error: "not found" }, 404);
      }));

      await open(task);
      type(title(), "Submitted title");
      act(() => button("立即运行").click());
      expect(puts).toHaveLength(1);
      type(title(), "Still editing");
      await act(async () => answer(json({ task: { ...task, title: "Submitted title", model_revision: 2, state_note: newerNote } })));
      expect(title().value).toBe("Still editing");
      expect(stateNote().value).toBe("newer note");
      await act(async () => button("保存").click());
      expect(puts[1]).toMatchObject({ title: "Still editing" });
      expect(puts[1]).not.toHaveProperty("state_text");
      expect(puts[1]).not.toHaveProperty("state_revision");
    });

    it("saves a changed note with its original revision and keeps the draft if the hub rejects it", async () => {
      const puts: Record<string, unknown>[] = [];
      vi.stubGlobal("fetch", vi.fn(async (_input: RequestInfo | URL, init?: RequestInit) => {
        if (init?.method === "PUT") {
          puts.push(JSON.parse(String(init.body)));
          return json({ error: "任务状态笔记已更新。请重新打开编辑器后再试。", code: "task_state_changed" }, 409);
        }
        return json({ error: "not found" }, 404);
      }));

      await open(taskWithNote());
      type(stateNote(), "manual note");
      await act(async () => button("保存").click());

      expect(puts).toHaveLength(1);
      expect(puts[0]).toMatchObject({ state_text: "manual note", state_revision: 1 });
      expect(puts[0]).not.toHaveProperty("state_note");
      expect(stateNote().value).toBe("manual note");
      expect(document.body.textContent).toContain("任务状态笔记已更新。请重新打开编辑器后再试。");
    });
  });
});

describe("agent", () => {
  isolateBlock();

  beforeAll(() => {
    mediaStub.use = agentStubs.matchMedia as typeof mediaStub.use;
    return () => { mediaStub.use = mediaStub.none; };
  });

  const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });

  let host: HTMLDivElement;

  let root: Root;

  const stateBefore = {
    assistant: getState().assistant,
    features: getState().features,
    machines: getState().machines,
    sessions: getState().sessions,
  };

  const type = (el: HTMLInputElement | HTMLTextAreaElement, value: string) => act(() => {
    const proto = el instanceof HTMLTextAreaElement ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
    Object.getOwnPropertyDescriptor(proto, "value")!.set!.call(el, value);
    el.dispatchEvent(new Event("input", { bubbles: true }));
  });

  const select = (el: HTMLSelectElement, value: string) => act(() => {
    Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, "value")!.set!.call(el, value);
    el.dispatchEvent(new Event("change", { bubbles: true }));
  });

  beforeEach(() => {
    Object.assign(getState(), {
      assistant: { machine_id: "server", timezone: "Asia/Shanghai", conversations: [] },
      features: [TASK_AGENT_TARGET_FEATURE, TASK_PUSH_FEATURE],
      machines: [{ id: "workbox", name: "Work Box", online: true }],
      sessions: {
        workbox: [
          { machine_id: "workbox", session_id: "sess-ops", title: "Ops Bot", cwd: "/repo/ops", status: "done", state: "idle", agent: "agy", updated_at: "2026-11-29T08:00:00Z" },
          { machine_id: "workbox", session_id: "sess-chat", title: "Assistant", cwd: "/home", status: "done", assistant: true },
        ],
      },
    });
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    Object.assign(getState(), stateBefore);
    vi.unstubAllGlobals();
  });

  describe("TaskEditor & Routines direct Agent target UX", () => {
    it("switches to reuse_agent, lists only coding Agents, hides Assistant chat section, and saves agent_target", async () => {
      const posts: Record<string, unknown>[] = [];
      vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
        const path = new URL(String(input), "http://localhost").pathname;
        if (path === "/api/v1/assistant/tasks" && init?.method === "POST") {
          const body = JSON.parse(String(init.body));
          posts.push(body);
          return json({ task: { id: "task_1", ...body } });
        }
        return json({ error: "not found" }, 404);
      }));

      await act(async () => root.render(<><TaskEditor task={blankTask()} onClose={() => {}} onSaved={() => {}} onDeleted={() => {}} /><Toasts /></>));
      const dialog = () => document.querySelector<HTMLElement>('[role="dialog"]')!;
      const btn = (label: string) => [...dialog().parentElement!.querySelectorAll("button")].find((b) => b.textContent === label)!;

      await act(async () => { btn("复用已有 Agent").click(); });
      await act(async () => vi.dynamicImportSettled());
      await vi.waitFor(() => expect(dialog().querySelectorAll("select").length).toBeGreaterThanOrEqual(2));

      // Assistant-only chat section is hidden; computer & existing Agent dropdowns are shown.
      expect(dialog().textContent).not.toContain("在同一个对话里运行");
      const selects = [...dialog().querySelectorAll("select")];
      const sessionSelect = selects[1];
      const optionTexts = [...sessionSelect.options].map((o) => o.textContent);
      expect(optionTexts.some((txt) => txt?.includes("Ops Bot"))).toBe(true);
      expect(optionTexts.some((txt) => txt?.includes("Assistant"))).toBe(false);

      // Fill title, select Ops Bot, fill prompt, and submit.
      type(dialog().querySelector<HTMLInputElement>("input:not([type])")!, "DM Patrol");
      select(sessionSelect, "sess-ops");
      type(dialog().querySelector("textarea")!, "Check DMs");

      await act(async () => btn("添加").click());
      expect(posts).toHaveLength(1);
      expect(posts[0].agent_target).toEqual({
        mode: "reuse_agent",
        machine_id: "workbox",
        session_id: "sess-ops",
        if_busy: "skip",
      });
    });

    it("supports new_agent default first-create-then-reuse and fresh_each_run toggle", async () => {
      vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL) => {
        const path = new URL(String(input), "http://localhost").pathname;
        if (path.includes("/launchers")) return json({ launchers: [{ name: "claude", agent: "claude" }], default: { provider: "launcher.claude" } });
        if (path.includes("/models")) return json({ agent: "claude", models: [] });
        return json({ error: "not found" }, 404);
      }));

      await act(async () => root.render(<><TaskEditor task={blankTask()} onClose={() => {}} onSaved={() => {}} onDeleted={() => {}} /><Toasts /></>));
      const dialog = () => document.querySelector<HTMLElement>('[role="dialog"]')!;
      const btn = (label: string) => [...dialog().parentElement!.querySelectorAll("button")].find((b) => b.textContent === label)!;

      await act(async () => { btn("新开 Agent").click(); });
      await act(async () => vi.dynamicImportSettled());
      await vi.waitFor(() => expect(dialog().textContent).toContain("首次定时触发时在目标电脑新建一个专属 Agent"));
      const freshLabel = [...dialog().querySelectorAll("label")].find((l) => l.textContent?.includes("每次运行都新建独立 Agent"))!;
      const checkbox = freshLabel.querySelector<HTMLInputElement>('input[type="checkbox"]')!;
      expect(checkbox.checked).toBe(false);
      act(() => checkbox.click());
      expect(dialog().textContent).toContain("每次定时触发都会启动一个全新独立的 Agent");
    });

    it("shows bound Agent label and direct session link in Routines list", async () => {
      const reuseTask: Task = {
        id: "fu_ops",
        title: "DM Patrol",
        prompt: "Check DMs",
        repeat: "interval",
        every_minutes: 30,
        enabled: true,
        push: "asked",
        agent_target: { mode: "reuse_agent", machine_id: "workbox", session_id: "sess-ops", machine_name: "Work Box", session_title: "Ops Bot" },
      };
      vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL) => {
        const path = new URL(String(input), "http://localhost").pathname;
        if (path === "/api/v1/assistant/tasks") return json({ tasks: [reuseTask] });
        if (path === "/api/v1/assistant/runs") return json({ runs: [] });
        if (path === "/api/v1/model-config") return json({ providers: [] });
        return json({});
      }));

      await act(async () => root.render(<Routines />));
      await vi.waitFor(() => expect(host.textContent).toContain("复用 Agent · Work Box / Ops Bot"));
      const link = host.querySelector<HTMLAnchorElement>('a[href*="/s/workbox/sess-ops"]');
      expect(link).toBeTruthy();
      expect(link?.textContent).toContain("打开 Agent · Ops Bot");
    });
  });
});

describe("execution", () => {
  isolateBlock();

  beforeAll(() => loadPages(),60_000);

  let host:HTMLDivElement, root:Root;

  let saved:Task, writes:Record<string,unknown>[], reject:boolean;

  let catalog:'available'|'missing'|'failed'|'omitted';

  const onSaved=vi.fn(), onClose=vi.fn();

  const flush=async()=>{for(let i=0;i<12;i++) await act(async()=>{await Promise.resolve();});};

  const field=(label:string)=>[...document.querySelectorAll('label')].find((el)=>el.textContent?.startsWith(label))!.querySelector<HTMLInputElement|HTMLSelectElement>('input,select')!;

  const change=async(el:HTMLInputElement|HTMLSelectElement,value:string)=>{
   await act(async()=>{
    const prototype=el instanceof HTMLSelectElement?HTMLSelectElement.prototype:HTMLInputElement.prototype;
    Object.getOwnPropertyDescriptor(prototype,'value')!.set!.call(el,value);
    el.dispatchEvent(new Event(el instanceof HTMLSelectElement?'change':'input',{bubbles:true}));
   });await flush();
  };

  const click=async(label:string)=>{
   const button=[...document.querySelectorAll('button')].find((b)=>b.textContent?.trim()===label)!;
   expect(button).toBeTruthy();await act(async()=>button.click());await flush();
  };

  beforeEach(()=>{
   resetManagerChoice();setRosterDefault('assistant');
   writes=[];reject=false;catalog='available';onSaved.mockClear();onClose.mockClear();
   saved={...blankTask(),id:'job',title:'Check files',prompt:'Summarize files',model_revision:0};
   Object.assign(getState(),{features:['task_execution'],machines:[{id:'box',name:'Computer',online:true}]});
   vi.stubGlobal('fetch',vi.fn(async(input:RequestInfo|URL,init?:RequestInit)=>{
    const path=String(input);
    const reply=(body:unknown,status=200)=>new Response(JSON.stringify(body),{status});
    if(path.includes('/model-config/purposes/assistant'))return reply({purpose:{id:'assistant',machine_id:'box',effective:{provider:'launcher.claude',model:'main-model',effort:'high'},override:{}},providers:[]});
    if(path.includes('/models'))return reply({agent:path.includes('codex')?'codex':'claude',supports_start_effort:true,models:[{id:'agent-default',name:'Agent default',default:true,efforts:['low','high'],default_effort:'high'},{id:'test-model',name:'Test model',efforts:['low','high']}]});
    if(path.includes('/launchers')){
     if(catalog==='failed')return reply({error:'Launcher discovery unavailable'},503);
     if(catalog==='missing')return reply({launchers:[]});
     if(catalog==='omitted')return reply({});
     return reply({launchers:[{name:'claude',display_name:'Assistant',agent:'claude'},{name:'codex',display_name:'agents',agent:'codex'}]});
    }
    if(path.includes('/runs'))return reply({runs:[]});
    if(path.includes('/assistant/tasks')){
     const body=JSON.parse(String(init?.body));writes.push(body);
     if(reject)return reply({error:'Directory unavailable'},400);
     saved={...saved,...body};return reply({task:saved});
    }
    throw new Error(`unexpected request ${path}`);
   }));
   host=document.createElement('div');document.body.append(host);root=createRoot(host);
  });

  afterEach(async()=>{await act(async()=>root.unmount());host.remove();resetManagerChoice();vi.unstubAllGlobals();});

  const expand=async(open=true)=>{await act(async()=>{document.querySelector<HTMLDetailsElement>('details')!.open=open;document.querySelector('details')!.dispatchEvent(new Event('toggle'));});await flush();};

  const render=async(task=saved,key='initial',expanded=true)=>{await act(async()=>root.render(<><TaskEditor key={key} task={task} onSaved={onSaved} onClose={onClose} onDeleted={()=>{}}/><Toasts/></>));await flush();if(expanded)await expand();};

  it('reads execution defaults and catalogs through the same chosen assistant as the task PUT',async()=>{
   chooseManager('other');
   const fetcher=globalThis.fetch;
   const requests:{path:string;manager:string|null;method:string}[]=[];
   vi.stubGlobal('fetch',vi.fn((input:RequestInfo|URL,init?:RequestInit)=>{
    requests.push({path:String(input),manager:new Headers(init?.headers).get(MANAGER_HEADER),method:init?.method??'GET'});
    return fetcher(input,init);
   }));
   await render();
   await change(field(t('assistant-taskeditor.title_label')),'Other assistant task');
   await click(t('common.save'));
   for(const fragment of ['/purposes/assistant','/launchers?purpose=task','/models?','/assistant/tasks/job']){
    const request=requests.find(r=>r.path.includes(fragment));
    expect(request,fragment).toBeTruthy();
    expect(request?.manager).toBe('other');
   }
   expect(requests.find(r=>r.method==='PUT')?.manager).toBe('other');
   expect(writes).toHaveLength(1);
   for(const field of ['launcher','model','effort','execution_machine_id'])expect(writes[0]).not.toHaveProperty(field);
  });

  it('previews inherited execution above the prompt while collapsed and keeps defaults inherited on save',async()=>{
   await render(saved,'defaults',false);
   const details=document.querySelector<HTMLDetailsElement>('details')!;
   expect(details.open).toBe(false);
   expect(details.querySelector('summary')!.textContent).toContain('Assistant · claude · main-model · high');
   expect(details.compareDocumentPosition(document.querySelector('textarea')!) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
   await expand();
   for(const label of ['execution_computer','execution_agent','execution_directory']) expect(field(t(`assistant-taskeditor.${label}`)).value).toBe('');
   expect(field(t('settings-modelconfiguration.effort')).value).toBe('');
   expect(details.textContent).toContain(t('assistant-taskeditor.follow_assistant'));
   await change(field(t('assistant-taskeditor.title_label')),'Another title');
   await click(t('common.save'));
   for(const key of ['launcher','model','effort','cwd','execution_machine_id']) expect(writes[0]).not.toHaveProperty(key);
  });

  it('saves an agent, a model and a directory without changing Main chat; reopens the saved choices',async()=>{
   await render();
   await change(field(t('assistant-taskeditor.execution_agent')),'codex');
   await expand(false);
   expect(document.querySelector('summary')!.textContent).toContain('agents · codex · agent-default · high');
   await expand();
   const modelButton=[...document.querySelectorAll('button')].find((b)=>b.getAttribute('aria-expanded')==='false'&&b.querySelector('span'))!;
   await act(async()=>modelButton.click());await flush();
   const modelChoice=[...document.querySelectorAll('button')].find((b)=>b.textContent?.includes('Test model'))!;
   expect(modelChoice).toBeTruthy();await act(async()=>modelChoice.click());await flush();
   await change(field(t('settings-modelconfiguration.effort')),'high');
   await expand(false);
   expect(document.querySelector('summary')!.textContent).toContain('agents · codex · test-model · high');
   await expand();
   await change(field(t('assistant-taskeditor.execution_directory')),'/work/project');
   await click(t('common.save'));
   expect(writes).toEqual([expect.objectContaining({launcher:'codex',model:'test-model',effort:'high',cwd:'/work/project',model_revision:0})]);
   expect(onSaved).toHaveBeenCalledOnce();expect(onClose).toHaveBeenCalledOnce();
   await render(saved,'reopen');
   expect(field(t('assistant-taskeditor.execution_agent')).value).toBe('codex');
   expect(field(t('assistant-taskeditor.execution_directory')).value).toBe('/work/project');
   expect(document.body.textContent).toContain('Test model');
  });

  it('keeps a directory draft after a refused save',async()=>{
   await render();await change(field(t('assistant-taskeditor.execution_directory')),'/work/missing');reject=true;
   await click(t('common.save'));
   expect(onSaved).not.toHaveBeenCalled();expect(onClose).not.toHaveBeenCalled();
   expect(field(t('assistant-taskeditor.execution_directory')).value).toBe('/work/missing');
  });

  it.each(['model','effort'] as const)('submits only the %s edit and accepts the server-pinned provider and computer',async(kind)=>{
   const fetcher=globalThis.fetch;
   vi.stubGlobal('fetch',vi.fn(async(input:RequestInfo|URL,init?:RequestInit)=>{
    const path=String(input);
    if(path.endsWith('/assistant/tasks/job/run'))return new Response(JSON.stringify({error:'Run unavailable'}),{status:503});
    const response=await fetcher(input,init);
    if(path.endsWith('/assistant/tasks/job')&&init?.method==='PUT'&&writes.length===1){
     saved={...saved,launcher:'claude',execution_machine_id:'box',model_revision:1};
     return new Response(JSON.stringify({task:saved}));
    }
    return response;
   }));
   await render();
   if(kind==='model'){
    const picker=[...document.querySelectorAll('button')].find(b=>b.getAttribute('aria-expanded')==='false'&&b.querySelector('span'))!;
    await act(async()=>picker.click());await flush();
    const choice=[...document.querySelectorAll('button')].find(b=>b.textContent?.includes('Test model'))!;
    await act(async()=>choice.click());await flush();
   }else await change(field(t('settings-modelconfiguration.effort')),'low');
   await click(t('assistant-taskeditor.run_now'));
   expect(writes).toHaveLength(1);
   expect(writes[0]).toMatchObject({[kind]:kind==='model'?'test-model':'low',model_revision:0});
   for(const key of ['launcher','execution_machine_id',kind==='model'?'effort':'model'])expect(writes[0]).not.toHaveProperty(key);
   expect(onSaved).toHaveBeenCalledWith(expect.objectContaining({launcher:'claude',execution_machine_id:'box',model_revision:1}));
   expect(onClose).not.toHaveBeenCalled();
   expect(field(t('assistant-taskeditor.execution_agent')).value).toBe('claude');
   expect(field(t('assistant-taskeditor.execution_computer')).value).toBe('box');
   // Clear from the retained form, without reopening it to refresh the draft.
   await change(field(t('assistant-taskeditor.execution_computer')),'');
   await click(t('common.save'));
   expect(writes[1]).toMatchObject({execution_machine_id:'',model_revision:1});
   for(const key of ['launcher','model','effort'])expect(writes[1]).not.toHaveProperty(key);
   expect(saved.execution_machine_id).toBe('');
  });

  it.each(['model','effort'] as const)('retains canonical pins after a failed Run now and an unrelated pending %s save edit',async(kind)=>{
   const fetcher=globalThis.fetch;
   let answer!:(response:Response)=>void;
   let moveDefaults=false,runRequests=0;
   vi.stubGlobal('fetch',vi.fn(async(input:RequestInfo|URL,init?:RequestInit)=>{
    const path=String(input);
    if(path.endsWith('/assistant/tasks/job/run')){
     runRequests++;
     return new Response(JSON.stringify({error:'Run unavailable'}),{status:503});
    }
    if(path.includes('/model-config/purposes/assistant')&&moveDefaults)return new Response(JSON.stringify({purpose:{id:'assistant',machine_id:'remote',effective:{provider:'launcher.codex',model:'other-model'},override:{}},providers:[]}));
    const response=await fetcher(input,init);
    if(path.endsWith('/assistant/tasks/job')&&init?.method==='PUT'&&writes.length===1){
     saved={...saved,launcher:'claude',execution_machine_id:'box',model_revision:1,execution:{machine_id:'box',launcher:'claude',model:kind==='model'?'test-model':undefined,effort:kind==='effort'?'low':undefined,cwd:'/work/project'}};
     return new Promise<Response>(resolve=>{answer=resolve;});
    }
    if(path.endsWith('/assistant/tasks/job')&&init?.method==='PUT'&&moveDefaults){
     saved={...saved,execution:{machine_id:saved.execution_machine_id||'remote',launcher:saved.launcher||'codex',model:saved.model,effort:saved.effort,cwd:saved.cwd}};
     return new Response(JSON.stringify({task:saved}));
    }
    return response;
   }));
   await render();
   await change(field(t('assistant-taskeditor.execution_directory')),'/work/project');
   if(kind==='model'){
    const picker=[...document.querySelectorAll('button')].find(b=>b.getAttribute('aria-expanded')==='false'&&b.querySelector('span'))!;
    await act(async()=>picker.click());await flush();
    const choice=[...document.querySelectorAll('button')].find(b=>b.textContent?.includes('Test model'))!;
    await act(async()=>choice.click());await flush();
   }else await change(field(t('settings-modelconfiguration.effort')),'low');
   await click(t('assistant-taskeditor.run_now'));
   expect(writes).toHaveLength(1);
   await change(field(t('assistant-taskeditor.title_label')),'Edited while saving');
   await act(async()=>answer(new Response(JSON.stringify({task:saved}))));await flush();
   expect(onClose).not.toHaveBeenCalled();
   expect(runRequests).toBe(1);
   expect(document.body.textContent).toContain('Run unavailable');
   expect(document.body.textContent).not.toContain(t('assistant-taskeditor.run_started',{title:saved.title}));
   expect(field(t('assistant-taskeditor.title_label')).value).toBe('Edited while saving');
   expect.soft(field(t('assistant-taskeditor.execution_agent')).value).toBe('claude');
   expect.soft(field(t('assistant-taskeditor.execution_computer')).value).toBe('box');
   expect(field(t('assistant-taskeditor.execution_directory')).value).toBe('/work/project');
   // Stay in the same form after defaults move; reopening would hide the stale-draft bug.
   moveDefaults=true;
   await change(field(t('assistant-taskeditor.title_label')),'Edited after failure');
   await click(t('common.save'));
   expect(writes[1]).toMatchObject({title:'Edited after failure'});
   for(const key of ['launcher','model','effort','cwd','execution_machine_id','model_revision'])expect(writes[1]).not.toHaveProperty(key);
   expect(saved).toMatchObject({launcher:'claude',execution_machine_id:'box',model_revision:1,[kind]:kind==='model'?'test-model':'low',cwd:'/work/project'});
   expect(saved.execution).toMatchObject({machine_id:'box',launcher:'claude'});
   expect(runRequests).toBe(1);
   expect(onClose).toHaveBeenCalledOnce();
  });

  it.each([{launcher:'claude'},{effort:'high'},{launcher:'claude',effort:'high'}])('edits a legacy source task without turning its saved choices into new overrides: %j',async(binding)=>{
   saved={...saved,...binding,session_id:'origin',machine_id:'box'};
   await render();
   await change(field(t('assistant-taskeditor.title_label')),'Updated legacy task');
   const save=()=>[...document.querySelectorAll('button')].find(b=>b.textContent?.trim()===t('common.save'))!;
   expect(save().disabled).toBe(false);
   expect(document.body.textContent).not.toContain(t('assistant-taskeditor.execution_own_chat'));
   await click(t('common.save'));
   expect(writes).toHaveLength(1);
   expect(writes[0]).toMatchObject({title:'Updated legacy task',session_id:'origin'});
   for(const key of ['launcher','model','effort','cwd','execution_machine_id','model_revision'])expect(writes[0]).not.toHaveProperty(key);
   await change(field(t('settings-modelconfiguration.effort')),'low');
   expect(save().disabled).toBe(true);
   expect(document.body.textContent).toContain(t('assistant-taskeditor.execution_own_chat'));
   expect(writes).toHaveLength(1);
  });

  it('blocks a pinned inherited computer with a source chat and validates toggling the source back on',async()=>{
   saved={...saved,session_id:'origin',machine_id:'box'};
   await render();
   await change(field(t('assistant-taskeditor.execution_computer')),'box');
   const save=()=>[...document.querySelectorAll('button')].find(b=>b.textContent?.trim()===t('common.save'))!;
   expect(save().disabled).toBe(true);
   expect(document.body.textContent).toContain(t('assistant-taskeditor.execution_own_chat'));
   const toggle=()=>document.querySelector<HTMLButtonElement>(`[role="switch"][aria-label="${t('assistant-taskeditor.resume_chat')}"]`)!;
   await act(async()=>toggle().click());await flush();
   expect(save().disabled).toBe(false);
   await act(async()=>toggle().click());await flush();
   expect(save().disabled).toBe(true);
   expect(writes).toEqual([]);
   await change(field(t('assistant-taskeditor.execution_computer')),'');
   await change(field(t('assistant-taskeditor.title_label')),'Updated source task');
   expect(save().disabled).toBe(false);
   await click(t('common.save'));
   expect(writes[0].session_id).toBe('origin');
   expect(writes[0]).not.toHaveProperty('execution_machine_id');
  });

  it('saves execution choices for a fresh recurring task while retaining its source chat', async () => {
   const source = { ...saved, repeat: 'interval' as const, every_minutes: 30, session_id: 'origin', machine_id: 'box' };
   await render(source);
   await change(field(t('assistant-taskeditor.execution_computer')), 'box');
   await change(field(t('assistant-taskeditor.execution_directory')), '/work/project');
   const save = () => [...document.querySelectorAll('button')].find(b => b.textContent?.trim() === t('common.save'))!;
   expect(save().disabled).toBe(true);
   const fresh = field(t('assistant-taskeditor.fresh_each_run'));
   await act(async () => fresh.click());
   await flush();
   expect(save().disabled).toBe(false);
   expect(document.body.textContent).not.toContain(t('assistant-taskeditor.execution_own_chat'));
   await click(t('common.save'));
   expect(writes[0]).toMatchObject({ session_id: 'origin', fresh_each_run: true, execution_machine_id: 'box', cwd: '/work/project', model_revision: 0 });
   await act(async () => fresh.click());
   await flush();
   expect(save().disabled).toBe(true);
  });

  it('lets a historical source task clear a saved execution choice back to inheritance',async()=>{
   saved={...saved,session_id:'origin',execution_machine_id:'box'};
   await render();
   await change(field(t('assistant-taskeditor.title_label')),'Updated source task');
   const save=[...document.querySelectorAll('button')].find(b=>b.textContent?.trim()===t('common.save'))!;
   expect(save.disabled).toBe(true);
   await change(field(t('assistant-taskeditor.execution_computer')),'');
   expect(save.disabled).toBe(false);
   await click(t('common.save'));
   expect(writes[0]).toMatchObject({session_id:'origin',execution_machine_id:''});
  });

  it.each(['missing','failed','omitted'] as const)('clears a saved launcher to inheritance with a %s catalog and reopens the cleared values',async(status)=>{
   catalog=status;
   saved={...saved,session_id:'origin',launcher:'unavailable-agent',model:'saved-model',effort:'high'};
   await render();
   const agent=field(t('assistant-taskeditor.execution_agent')) as HTMLSelectElement;
   expect(agent.value).toBe('unavailable-agent');
   expect(agent.selectedOptions[0].textContent).toContain(t('assistant-taskeditor.execution_unavailable'));
   const save=()=>[...document.querySelectorAll('button')].find(b=>b.textContent?.trim()===t('common.save'))!;
   expect(save().disabled).toBe(true);
   expect(writes).toEqual([]);
   expect(agent.disabled).toBe(false);
   if(status==='failed')expect(document.body.textContent).toContain('Launcher discovery unavailable');
   await change(agent,'');
   expect(save().disabled).toBe(false);
   expect(document.querySelector('summary')!.textContent).toContain('claude · main-model · high');
   await click(t('common.save'));
   expect(writes).toEqual([expect.objectContaining({session_id:'origin',launcher:'',model:'',effort:''})]);
   expect(onSaved).toHaveBeenCalledOnce();
   await render(saved,'reopen-cleared');
   expect(field(t('assistant-taskeditor.execution_agent')).value).toBe('');
   expect(field(t('settings-modelconfiguration.effort')).value).toBe('');
   expect(document.body.textContent).not.toContain('saved-model');
   expect(document.body.textContent).not.toContain('unavailable-agent');
  });

  it('preserves saved launcher, model and effort after discovery fails until the user clears them',async()=>{
   catalog='failed';
   saved={...saved,launcher:'codex',model:'saved-model',effort:'high'};
   await render();
   expect(field(t('assistant-taskeditor.execution_agent')).value).toBe('codex');
   await change(field(t('assistant-taskeditor.title_label')),'Updated title');
   await click(t('common.save'));
   for(const key of ['launcher','model','effort'])expect(writes[0]).not.toHaveProperty(key);
   expect(saved).toMatchObject({launcher:'codex',model:'saved-model',effort:'high'});
  });

  it.each([[404,false],[200,false],[503,false],[404,true]] as const)('edits and saves an unknown model with catalog status %s (delayed: %s)',async(status,delayed)=>{
   const fetcher=globalThis.fetch;
   let releaseCatalog:(response:Response)=>void=()=>{};
   const response=()=>new Response(JSON.stringify(status===200?{agent:'claude',models:[]}:{error:'No model catalog'}),{status});
   const catalogResponse=delayed?new Promise<Response>(resolve=>{releaseCatalog=resolve;}):Promise.resolve(response());
   vi.stubGlobal('fetch',vi.fn((input:RequestInfo|URL,init?:RequestInit)=>String(input).includes('/models')
    ? catalogResponse
    : fetcher(input,init)));
   saved={...saved,launcher:'claude',model:'saved-unknown',effort:'low',execution_machine_id:'box',model_revision:4};
   await render();
   if(delayed){
    expect(document.querySelector<HTMLFieldSetElement>('fieldset')!.disabled).toBe(true);
    await change(field(t('assistant-taskeditor.title_label')),'Edited while catalog loads');
    await act(async()=>releaseCatalog(response()));await flush();
   }
   expect(document.body.textContent).toContain('saved-unknown');
   expect(field(t('settings-modelconfiguration.effort')).value).toBe('low');
   const picker=document.querySelector<HTMLButtonElement>('fieldset button[aria-expanded]')!;
   expect(picker.closest('fieldset')!.disabled).toBe(false);
   await act(async()=>picker.click());await flush();
   const search=document.querySelector<HTMLInputElement>(`input[aria-label="${t('ui-modelpicker.search_label')}"]`)!;
   await change(search,'manual-model');
   const choice=[...document.querySelectorAll<HTMLButtonElement>('button[role="option"]')].find(b=>b.textContent?.includes('manual-model'))!;
   expect(choice).toBeTruthy();await act(async()=>choice.click());await flush();
   await click(t('common.save'));
   expect(writes).toEqual([expect.objectContaining({model:'manual-model',model_revision:4})]);
   for(const key of ['launcher','effort','execution_machine_id'])expect(writes[0]).not.toHaveProperty(key);
   expect(saved).toMatchObject({model:'manual-model',launcher:'claude',effort:'low',execution_machine_id:'box'});
   expect(onClose).toHaveBeenCalledOnce();
  });
});
