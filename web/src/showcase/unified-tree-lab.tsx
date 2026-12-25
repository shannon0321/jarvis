// Dev-only interactive mock-data lab for the real production Unified Single Tree (`TaskPage` + `MissionProvider` +
// `UnifiedGoalTree` + `UnifiedSingleTree` + `Glide tree`). Not shipped in production builds.
// Covers all 5 boundary scenarios + goals of topics at 5, 20 and 100 subtasks + live state transition stress tests +
// Dark/Light + responsive widths. `?bare` leaves the column alone on the page, as wide as `width` and no wider than it.
import { StrictMode, useEffect, useState } from "react";
import { createRoot } from "react-dom/client";
import { initI18n } from "../i18n";
import "../styles.css";
import type { Todo, TodoAgent } from "../lib/todos";
import type { Interaction, Machine, Session } from "../lib/types";
import { todoView } from "../test-support/todo-view";

// Whatever says t() at load waits for the catalog: imported before it, its words would be their keys.
await initI18n();
const [{ getCockpit, setWhole }, { getState, putTodo, upsertSession }, { rowsHello }, { MissionProvider }, { TaskPage }] = await Promise.all([
  import("../lib/cockpit"),
  import("../lib/store"),
  import("../lib/rows/store"),
  import("../views/cockpit/mission-context"),
  import("../views/cockpit/TaskBrief"),
]);

// What the hub would push of each computer's sessions: with it, an Agent whose row is missing reads as gone.
let pushed: { kind: string; scope: string; digest: string; rows: unknown[] }[] = [];

// Stub fetch so useTodoDetail / repositories never hit a real network during mock-lab runs.
window.fetch = async (input) => {
  const url = typeof input === "string" ? input : input instanceof URL ? input.href : input.url;
  if (url.includes("/repositories")) return Response.json({ schema_version: 1, manager: "assistant", todo_id: decodeURIComponent(url.split("/").at(-2)!), revision: 1, repositories: [] });
  if (url.includes("/rows")) return Response.json({ event_stream: "lab", event_seq: 1, sets: pushed });
  if (url.includes("/todos/")) {
    const id = decodeURIComponent(url.split("/todos/")[1]!.split("?")[0]!);
    const todo = getState().todos.find((x) => x.id === id);
    return Response.json({ todo, rounds: [], rounds_total: 0, decisions: [] });
  }
  return Response.json({});
};

type ScenarioId = "s1_large" | "s2_no_sup" | "s3_single" | "s5_extreme" | "swarm_5" | "swarm_20" | "swarm_100";
const SCENARIOS: readonly ScenarioId[] = ["s1_large", "s2_no_sup", "s3_single", "s5_extreme", "swarm_5", "swarm_20", "swarm_100"];

interface Built { taskId: string; todos: Todo[]; sessions: Session[]; interactions?: Interaction[]; agent?: { mid: string; sid: string } }

const MACHINES: Machine[] = [
  { id: "box", name: "dev-linux-01", online: true },
  { id: "mac", name: "dev-mac-02", online: true },
  { id: "off", name: "dev-offline-03", online: false },
];

// Real brand ids, the first on its command line, so the logos and the CLI badge take the room they take live.
const PROFILES = [
  { agent: "claude", model: "model-pro-1", effort: "max", agent_surface: "cli" },
  { agent: "codex", model: "model-fast-2", effort: "high", agent_surface: undefined },
  { agent: "agy", model: "model-reason-3", effort: "xhigh", agent_surface: undefined },
] as const;

/** How one subtask of a topic stands. `gone`: its Agent's row left the hub; `off`: its computer is offline. */
type Stand = "run" | "rework" | "ask" | "fail" | "wait" | "queued" | "done" | "gone" | "off";

/** A goal of topics, each with its subtasks, and a subtask of its own: "swarm_5" is two topics, "swarm_20" four of five,
 *  "swarm_100" ten of ten. `focus` puts the Agent of one subtask in the middle. */
function makeSwarm(id: "swarm_5" | "swarm_20" | "swarm_100", focus: boolean): Built {
  const now = Date.now();
  const iso = (minAgo: number) => new Date(now - minAgo * 60_000).toISOString();
  const [p0, p1] = PROFILES;
  const topics: [string, [string, Stand][]][] = id === "swarm_5"
    ? [["Visual polish", [["Contrast of the status marks", "run"], ["Spacing of the composer row", "rework"], ["Icon weight in the sidebar", "ask"]]],
      ["Inbox", [["Delivery ledger", "done"], ["Sender names", "gone"]]]]
    : id === "swarm_20"
    ? [["Visual polish", [["Contrast of the status marks", "run"], ["Spacing of the composer row", "rework"], ["Icon weight in the sidebar", "ask"], ["Chip corners", "done"], ["Focus rings", "queued"]]],
      ["Inbox", [["Delivery ledger", "done"], ["Sender names", "fail"], ["Merging repeats", "run"], ["Digest times", "wait"], ["Archive search", "queued"]]],
      ["Extensions", [["Manifest checks", "run"], ["Settings pages", "run"], ["Install flow", "done"], ["Update notices", "wait"], ["Sandbox limits", "off"]]],
      ["Docs", [["Getting started", "done"], ["Upgrade guide", "done"], ["API reference", "wait"], ["Screenshots", "wait"], ["Changelog", "queued"]]]]
    : ["Visual polish", "Inbox", "Extensions", "Docs", "Terminals", "Voice", "Search", "Sharing", "Usage", "Backups"].map((name, at): [string, [string, Stand][]] => [name, Array.from({ length: 10 }, (_, i): [string, Stand] => [
      `${name} step ${i + 1}`,
      at === 0 && i === 2 ? "ask" : i < 4 ? "done" : at < 3 && i < 6 ? "run" : i < 7 ? "wait" : "queued",
    ])]);

  const lead: TodoAgent = { machine_id: "box", session_id: "lead", linked_at: iso(300), source: "leader", agent: p0.agent, cwd: "/work/example-app", title: "Supervisor · Release" } as TodoAgent;
  const sessions: Session[] = [
    { machine_id: "box", session_id: "main", title: "Main", cwd: "/work/example-app", state: "idle", status: "idle", assistant: true, updated_at: iso(2) } as Session,
    { machine_id: "box", session_id: "lead", title: "Supervisor · Release", cwd: "/work/example-app", agent: p0.agent, model: p0.model, effort: p0.effort, state: "idle", status: "idle", todo_role: "leader", updated_at: iso(1) } as Session,
  ];
  const supervised = (state: string, round = 0) => ({ supervisor: "box/lead", state, round, done_when: ["Verified"] });
  const goal: Todo = {
    id: "goal_lab", title: "Release train", origin: "main", created_at: iso(900), updated_at: iso(1), agents: [lead],
    supervision: supervised(""), view: todoView("agent_running"),
  } as Todo;
  const todos: Todo[] = [goal];
  const interactions: Interaction[] = [];
  let agent: Built["agent"], made = 0;
  topics.forEach(([title, parts], t) => {
    const busy = parts.some(([, stand]) => stand === "run" || stand === "rework" || stand === "gone" || stand === "off");
    todos.push({ id: `topic${t}`, title, part_of: "goal_lab", origin: "main", created_at: iso(800 - t), updated_at: iso(1), view: todoView(busy ? "agent_running" : "parked") } as Todo);
    parts.forEach(([name, stand], i) => {
      const tid = `t${t}s${i}`, sid = `s${t}_${i}`, prof = PROFILES[made++ % PROFILES.length]!, machine = stand === "off" ? "off" : "box";
      const done = stand === "done", queued = stand === "queued";
      const state = stand === "ask" ? "needs_you" : stand === "run" || stand === "rework" || stand === "off" ? "working" : "idle";
      todos.push({
        id: tid, title: name, part_of: `topic${t}`, origin: "main", created_at: iso(700 - made), updated_at: iso(1 + i),
        done_at: done ? iso(20 + i) : undefined,
        agents: queued ? [] : [{ machine_id: machine, session_id: sid, linked_at: iso(200 - i), agent: prof.agent, cwd: "/work/example-app", title: name } as TodoAgent],
        start_error: stand === "fail" ? "The folder is not on this computer" : undefined,
        launch_state: queued ? "queued" : undefined,
        supervision: supervised(done ? "accepted" : stand === "rework" ? "rework" : stand === "wait" ? "parked" : "", stand === "rework" ? 1 : 0),
        view: done ? todoView("completed")
          : stand === "ask" ? todoView("agent_asks")
          : stand === "fail" ? todoView("failed_start")
          : stand === "wait" ? todoView("parked", { next_actor: "external", gate: { label: "Release window" } })
          : queued ? todoView("rest", { reason: "queued", next_actor: "system" })
          : todoView("agent_running"),
      } as Todo);
      // one whose row left the hub is never spinning, and says that it is out of reach
      if (!queued && stand !== "gone" && stand !== "fail") {
        sessions.push({ machine_id: machine, session_id: sid, title: name, cwd: "/work/example-app", agent: prof.agent, model: prof.model, effort: prof.effort, agent_surface: prof.agent_surface, state, status: state === "working" ? "working" : "idle", updated_at: iso(1 + i) } as Session);
      }
      if (stand === "ask") interactions.push({ id: `ix_${tid}`, kind: "question", machine_id: machine, session_id: sid, created_at: iso(3), questions: [{ question: "Which accent should the status marks use?" }] } as Interaction);
      if (focus && !agent && t === Math.min(2, topics.length - 1) && stand === "run") agent = { mid: machine, sid };
    });
  });
  todos.push({
    id: "solo", title: "Release notes", part_of: "goal_lab", origin: "main", created_at: iso(100), updated_at: iso(1),
    agents: [{ machine_id: "box", session_id: "solo", linked_at: iso(90), agent: p1.agent, cwd: "/work/example-app", title: "Release notes" } as TodoAgent],
    supervision: supervised(""), view: todoView("agent_running"),
  } as Todo);
  sessions.push({ machine_id: "box", session_id: "solo", title: "Release notes", cwd: "/work/example-app", agent: p1.agent, model: p1.model, effort: p1.effort, state: "working", status: "working", updated_at: iso(1) } as Session);
  return { taskId: "goal_lab", todos, sessions, interactions, agent };
}

function makeScenario(id: ScenarioId, focus = false): Built {
  if (id === "swarm_5" || id === "swarm_20" || id === "swarm_100") return makeSwarm(id, focus);
  const now = Date.now();
  const iso = (minAgo: number) => new Date(now - minAgo * 60_000).toISOString();
  const [p0, p1, p2] = PROFILES;
  const mainSession: Session = {
    machine_id: "box", session_id: "main", title: "Main", cwd: "/work/example-app",
    state: "idle", status: "idle", assistant: true, updated_at: iso(2),
  } as Session;
  const leadAgent: TodoAgent = {
    machine_id: "box", session_id: "lead", linked_at: iso(300), source: "leader",
    agent: p0.agent, cwd: "/work/example-app", title: "Supervisor · Release Track",
  } as TodoAgent;
  const leadSession: Session = {
    machine_id: "box", session_id: "lead", title: "Supervisor · Release Track", cwd: "/work/example-app",
    agent: p0.agent, model: p0.model, effort: p0.effort, state: "idle", status: "idle", todo_role: "leader", updated_at: iso(1),
  } as Session;

  if (id === "s3_single") {
    const t: Todo = {
      id: "single_t", title: "Waiting state & terminal channel v2 (nested collaborators)", origin: "main",
      created_at: iso(180), updated_at: iso(1), view: todoView("agent_running"),
      supervision: { supervisor: "box/lead", state: "", round: 0, done_when: ["Turn lifecycle verified", "Zero spinning on unavailable sub-agents"] },
      agents: [
        leadAgent,
        { machine_id: "box", session_id: "w_main", linked_at: iso(170), agent: p0.agent, cwd: "/work/example-app", title: "Primary worker" },
        { machine_id: "box", session_id: "h_live", source: "spawned", via: "box/w_main", linked_at: iso(60), agent: p1.agent, cwd: "/work/example-app", title: "verify: foreground telemetry" },
        { machine_id: "mac", session_id: "h_deep", source: "spawned", via: "box/h_live", linked_at: iso(40), agent: p2.agent, cwd: "/work/probe", title: "deep: remote child trace" },
        { machine_id: "box", session_id: "h_idle", source: "spawned", via: "box/w_main", linked_at: iso(90), agent: p2.agent, cwd: "/work/probe-lab", title: "probe: self-wake update order" },
        { machine_id: "box", session_id: "h_gone", source: "spawned", via: "box/w_main", linked_at: iso(85), agent: p0.agent, cwd: "/work/probe-lab", title: "probe 2: missing session row" },
        { machine_id: "off", session_id: "h_off", source: "spawned", via: "box/w_main", linked_at: iso(80), agent: p0.agent, cwd: "/work/probe-lab", title: "probe 3: offline computer check" },
        { machine_id: "box", session_id: "h_done", source: "spawned", via: "box/w_main", linked_at: iso(120), released_at: iso(15), agent: p2.agent, cwd: "/work/probe-lab", title: "baseline: transcript diff" },
      ] as TodoAgent[],
    } as Todo;
    // h_gone is intentionally omitted from sessions to exercise missing-row non-spinning display.
    const sessions: Session[] = [
      mainSession, leadSession,
      { machine_id: "box", session_id: "w_main", title: "Primary worker", cwd: "/work/example-app", agent: p0.agent, model: p0.model, effort: p0.effort, state: "working", status: "working", activity: "Running test suite", updated_at: iso(1) },
      { machine_id: "box", session_id: "h_live", title: "verify: foreground telemetry", cwd: "/work/example-app", agent: p1.agent, model: p1.model, effort: p1.effort, state: "working", status: "working", activity: "Reading file", updated_at: iso(1) },
      { machine_id: "mac", session_id: "h_deep", title: "deep: remote child trace", cwd: "/work/probe", agent: p2.agent, model: p2.model, effort: p2.effort, state: "working", status: "working", updated_at: iso(1) },
      { machine_id: "box", session_id: "h_idle", title: "probe: self-wake update order", cwd: "/work/probe-lab", agent: p2.agent, model: p2.model, effort: p1.effort, state: "idle", status: "idle", updated_at: iso(12) },
    ] as Session[];
    return { taskId: "single_t", todos: [t], sessions };
  }

  const withSupervisor = id !== "s2_no_sup";
  const extreme = id === "s5_extreme";
  const runTitles = extreme
    ? [
        "Super-long multi-clause engineering task title that must truncate cleanly without clipping focus rings or pushing layout horizontally across 300px/320px/372px/390px viewports",
        "Continuous_unbroken_identifier_without_spaces_alpha_beta_gamma_delta_epsilon_zeta_eta_theta_iota_kappa_lambda_mu",
        "Remote node fixed signing keep-alive and automated verification across multiple developer workstations",
      ]
    : [
        "Release train cross-review and serial blue-green rollout",
        "Knowledge context phase 1: standing rules & provenance",
        "Remote node signing keep-alive setup",
        "Fix escalated subtask question staying open after reply",
        "Fix missing-row sub-agent spinning state desync",
        "Right-rail live inspector zero-tab drilldown",
        "Unified single-tree architecture and FLIP spring motion",
      ];
  const waitTitles = [
    "Waiting state & terminal channel v2 (turn lifecycle)",
    "Knowledge context phase 2: code symbol freshness",
    "Knowledge context phase 3: automated compaction audit",
    "Cautious auto node update with bake window and rollback brake",
    "Remote workstation cold-start workspace inference fix",
  ];
  const doneCount = id === "s2_no_sup" ? 6 : 46;

  const goal: Todo = {
    id: "goal_lab",
    title: extreme ? "Extremely long parent goal heading spanning multiple lines to verify wrapping and PartsStrip alignment at 300px" : "Platform Release Track",
    origin: "main", created_at: iso(400), updated_at: iso(1),
    agents: withSupervisor ? [leadAgent] : [],
    supervision: withSupervisor ? { supervisor: "box/lead", state: "", round: 0, done_when: ["All subtasks verified"] } : undefined,
    view: todoView("agent_running", { steps: { done: doneCount, total: doneCount + runTitles.length + waitTitles.length, running: runTitles.length, queued: waitTitles.length } }),
  } as Todo;

  const todos: Todo[] = [goal];
  const sessions: Session[] = withSupervisor ? [mainSession, leadSession] : [mainSession];

  runTitles.forEach((title, i) => {
    const tid = `r${i}`, sid = `sr${i}`, prof = PROFILES[i % PROFILES.length]!;
    const agents: TodoAgent[] = [{ machine_id: "box", session_id: sid, linked_at: iso(200 - i * 4), agent: prof.agent, cwd: "/work/example-app", title } as TodoAgent];
    if (i === 0) {
      agents.push(
        { machine_id: "box", session_id: "c_r0_live", source: "spawned", via: `box/${sid}`, linked_at: iso(40), agent: p1.agent, cwd: "/work/example-app", title: "review: blue-green drain verify" } as TodoAgent,
        { machine_id: "mac", session_id: "c_r0_deep", source: "spawned", via: "box/c_r0_live", linked_at: iso(25), agent: p2.agent, cwd: "/work/probe", title: "deep: remote health check" } as TodoAgent,
        { machine_id: "box", session_id: "c_r0_idle", source: "spawned", via: `box/${sid}`, linked_at: iso(55), agent: p2.agent, cwd: "/work/example-app", title: "helper: staging diff standby" } as TodoAgent,
        { machine_id: "box", session_id: "c_r0_done", source: "spawned", via: `box/${sid}`, linked_at: iso(90), released_at: iso(10), agent: p0.agent, cwd: "/work/example-app", title: "audit: lockfile check" } as TodoAgent,
      );
      sessions.push(
        { machine_id: "box", session_id: "c_r0_live", title: "review: blue-green drain verify", cwd: "/work/example-app", agent: p1.agent, model: p1.model, effort: p1.effort, state: "working", status: "working", activity: "Running check", updated_at: iso(1) } as Session,
        { machine_id: "mac", session_id: "c_r0_deep", title: "deep: remote health check", cwd: "/work/probe", agent: p2.agent, model: p2.model, effort: p1.effort, state: "working", status: "working", updated_at: iso(1) } as Session,
        { machine_id: "box", session_id: "c_r0_idle", title: "helper: staging diff standby", cwd: "/work/example-app", agent: p2.agent, model: p2.model, effort: p1.effort, state: "idle", status: "idle", updated_at: iso(8) } as Session,
      );
    }
    todos.push({
      id: tid, title, part_of: "goal_lab", origin: "main", created_at: iso(200 - i * 4), updated_at: iso(1),
      agents,
      supervision: withSupervisor ? { supervisor: "box/lead", state: i === 3 ? "pending_review" : "", round: 0, done_when: ["Verified"] } : undefined,
      view: todoView("agent_running"),
    } as Todo);
    sessions.push({
      machine_id: "box", session_id: sid, title, cwd: "/work/example-app",
      agent: prof.agent, model: prof.model, effort: prof.effort, agent_surface: prof.agent_surface,
      state: i === 3 ? "idle" : "working", status: i === 3 ? "idle" : "working", activity: "Running command", updated_at: iso(1),
    } as Session);
  });

  waitTitles.forEach((title, i) => {
    const tid = `w${i}`, sid = `sw${i}`;
    const agents: TodoAgent[] = [{ machine_id: "box", session_id: sid, linked_at: iso(150 - i * 4), agent: p0.agent, cwd: "/work/example-app", title } as TodoAgent];
    if (i === 0) {
      agents.push(
        { machine_id: "box", session_id: "c_w0_p1", source: "spawned", via: `box/${sid}`, linked_at: iso(60), agent: p2.agent, cwd: "/work/probe-lab", title: "probe: self-wake update order" } as TodoAgent,
        { machine_id: "box", session_id: "c_w0_p2", source: "spawned", via: `box/${sid}`, linked_at: iso(50), agent: p2.agent, cwd: "/work/probe-lab", title: "probe 2: self-wake row" } as TodoAgent,
      );
      sessions.push(
        { machine_id: "box", session_id: "c_w0_p1", title: "probe: self-wake update order", cwd: "/work/probe-lab", agent: p2.agent, model: p2.model, effort: p1.effort, state: "idle", status: "idle", updated_at: iso(15) } as Session,
        { machine_id: "box", session_id: "c_w0_p2", title: "probe 2: self-wake row", cwd: "/work/probe-lab", agent: p2.agent, model: p2.model, effort: p1.effort, state: "idle", status: "idle", updated_at: iso(14) } as Session,
      );
    }
    todos.push({
      id: tid, title, part_of: "goal_lab", origin: "main", created_at: iso(150 - i * 4), updated_at: iso(10),
      agents,
      supervision: withSupervisor ? { supervisor: "box/lead", state: "parked", round: 0 } : undefined,
      view: todoView("parked", { wait: { kind: "outside", who: "Release queue", what: "Next slot", until: iso(-20) } }),
    } as Todo);
    sessions.push({
      machine_id: "box", session_id: sid, title, cwd: "/work/example-app", agent: p0.agent, model: p0.model, effort: p0.effort, state: "idle", status: "idle", updated_at: iso(10),
    } as Session);
  });

  for (let i = 0; i < doneCount; i++) {
    todos.push({
      id: `d${i}`, title: `Completed milestone #${i + 1} verified and merged`, part_of: "goal_lab", origin: "main",
      created_at: iso(600 - i), updated_at: iso(50 + i * 2), done_at: iso(50 + i * 2),
      agents: [], supervision: withSupervisor ? { supervisor: "box/lead", state: "accepted", round: 0 } : undefined,
      view: todoView("completed"),
    } as Todo);
  }

  if (id === "s1_large") {
    // Two Agents woken again after their subtasks were closed (`a2a_send`, a follow-up): no open subtask has them, so they
    // stand among the running rows of the goal.
    [
      { done: "d0", sid: "rw0", prof: p2, title: "Production watch and regression audit: build the sweep tooling" },
      { done: "d1", sid: "rw1", prof: p0, title: "Ship the new receipt layout folded by its first line" },
    ].forEach(({ done, sid, prof, title }) => {
      const closed = todos.find((x) => x.id === done)!;
      closed.agents = [{ machine_id: "box", session_id: sid, linked_at: iso(560), agent: prof.agent, cwd: "/work/example-app", title } as TodoAgent];
      sessions.push({
        machine_id: "box", session_id: sid, title, cwd: "/work/example-app", agent: prof.agent, model: prof.model, effort: prof.effort,
        agent_surface: prof.agent_surface, state: "working", status: "working", activity: "Sending a follow-up", updated_at: iso(1),
      } as Session);
    });
  }

  return { taskId: "goal_lab", todos, sessions };
}

function loadIntoStore(data: Built) {
  const byMachine: Record<string, Session[]> = { box: [], mac: [], off: [] };
  for (const s of data.sessions) (byMachine[s.machine_id] ??= []).push(s);
  Object.assign(getState(), {
    assistant: { machine_id: "box", main: "main", conversations: [data.sessions[0]] },
    todos: data.todos, todosLoaded: true, todosSupported: true, todosError: null,
    conn: "online", loaded: true, machines: MACHINES, sessions: byMachine, interactions: data.interactions ?? [],
  });
  const digest = `d${Date.now()}`;
  pushed = Object.entries(byMachine).map(([scope, list]) => ({ kind: "session", scope, digest, rows: list.map((row) => ({ id: row.session_id, row: { s: row, f: { state: row.state, project: row.cwd } } })) }));
  rowsHello({ sets: pushed.map(({ kind, scope }) => ({ kind, scope, digest })), legacy: [] });
}

function Lab() {
  const params = new URLSearchParams(location.search);
  const [scenario, setScenario] = useState<ScenarioId>((params.get("scenario") as ScenarioId) || "s1_large");
  const [theme, setTheme] = useState<"dark" | "light">(params.get("theme") === "light" ? "light" : "dark");
  const [width, setWidth] = useState<number>(Number(params.get("width")) || 372);
  const [taskId, setTaskId] = useState<string>("goal_lab");
  const [agent, setAgent] = useState<Built["agent"]>();
  const [rev, setRev] = useState(0);
  const bare = params.has("bare");

  useEffect(() => {
    document.documentElement.classList.toggle("dark", theme === "dark");
  }, [theme]);

  useEffect(() => {
    const built = makeScenario(scenario, params.has("focus"));
    loadIntoStore(built);
    for (const name of getCockpit().whole) setWhole(name, false);
    setTaskId(built.taskId);
    setAgent(built.agent);
    setRev((n) => n + 1);
  }, [scenario]);

  const mutateOne = (fromSection: "working" | "waiting", toSection: "working" | "waiting" | "done") => {
    const todos = getState().todos;
    const candidate = todos.find((x) => x.part_of === "goal_lab" && (fromSection === "working" ? !x.done_at && x.view?.section === "working" : !x.done_at && x.view?.section !== "working"));
    if (!candidate) return;
    const now = new Date().toISOString();
    const sid = candidate.agents?.[0]?.session_id;
    if (sid) {
      const s = getState().sessions.box?.find((x) => x.session_id === sid);
      if (s) upsertSession({ ...s, state: toSection === "working" ? "working" : "idle", status: toSection === "working" ? "working" : "idle", updated_at: now });
    }
    putTodo({
      ...candidate, updated_at: now,
      done_at: toSection === "done" ? now : undefined,
      supervision: candidate.supervision ? { ...candidate.supervision, state: toSection === "done" ? "accepted" : toSection === "waiting" ? "parked" : "" } : undefined,
      view: toSection === "done" ? todoView("completed") : toSection === "waiting" ? todoView("parked", { wait: { kind: "outside", who: "Release queue", what: "Next slot" } }) : todoView("agent_running"),
    });
  };

  // The first running subtask of the first topic with one finishes where it stands, to watch its tick.
  const finishInTopic = () => {
    const todos = getState().todos;
    const candidate = todos.find((x) => x.part_of?.startsWith("topic") && !x.done_at && x.view?.reason === "agent_running");
    if (!candidate) return;
    const now = new Date().toISOString(), sid = candidate.agents?.[0]?.session_id;
    const session = Object.values(getState().sessions).flat().find((x) => x.session_id === sid);
    if (session) upsertSession({ ...session, state: "idle", status: "idle", updated_at: now });
    putTodo({ ...candidate, updated_at: now, done_at: now, supervision: candidate.supervision && { ...candidate.supervision, state: "accepted" }, view: todoView("completed") });
  };

  const mutateThree = () => {
    mutateOne("working", "done");
    mutateOne("working", "done");
    mutateOne("waiting", "working");
  };

  const rail = (
    <div data-rail="standing" style={{ width: bare ? `min(100vw, ${width}px)` : width, height: bare ? "100dvh" : 840 }} className={`flex flex-col overflow-hidden bg-canvas ${bare ? "border-l border-line" : "rounded-[16px] border border-line shadow-raised"}`}>
      <MissionProvider key={rev}>
        <TaskPage id={taskId} title="" agent={agent} />
      </MissionProvider>
    </div>
  );
  if (bare) {
    return (
      <div className="flex min-h-dvh justify-end bg-page text-ink">
        {rail}
        <button type="button" data-sim="topic-done" onClick={finishInTopic} aria-label="Finish a subtask in a topic" className="fixed top-0 left-0 size-2 opacity-0" />
      </div>
    );
  }
  return (
    <div className="flex min-h-dvh flex-wrap items-start justify-center gap-6 bg-page p-5 text-ink">
      <div className="flex w-72 flex-col gap-3 rounded-card border border-line bg-canvas p-3 text-meta">
        <h1 className="text-card-title font-semibold">Unified Single Tree Lab</h1>
        <div className="flex flex-wrap gap-1.5">
          {SCENARIOS.map((id) => (
            <button key={id} type="button" onClick={() => setScenario(id)} className={`rounded-chip border border-line px-2 py-1 text-label ${scenario === id ? "bg-side-on font-semibold" : "bg-inset text-ink-2"}`}>{id}</button>
          ))}
        </div>
        <div className="flex gap-1.5">
          {(["dark", "light"] as const).map((th) => (
            <button key={th} type="button" onClick={() => setTheme(th)} className={`flex-1 rounded-chip border border-line py-1 text-label ${theme === th ? "bg-side-on font-semibold" : "bg-inset text-ink-2"}`}>{th}</button>
          ))}
        </div>
        <div className="flex flex-wrap gap-1">
          {[300, 320, 360, 372, 390].map((w) => (
            <button key={w} type="button" onClick={() => setWidth(w)} className={`rounded-chip border border-line px-2 py-1 text-label tabular-nums ${width === w ? "bg-side-on font-semibold" : "bg-inset text-ink-2"}`}>{w}px</button>
          ))}
        </div>
        <div className="grid grid-cols-2 gap-1.5 pt-1">
          <button type="button" data-sim="run-wait" onClick={() => mutateOne("working", "waiting")} className="rounded-control border border-line bg-surface px-2 py-1.5 text-label">Run → Wait</button>
          <button type="button" data-sim="wait-run" onClick={() => mutateOne("waiting", "working")} className="rounded-control border border-line bg-surface px-2 py-1.5 text-label">Wait → Run</button>
          <button type="button" data-sim="run-done" onClick={() => mutateOne("working", "done")} className="rounded-control border border-line bg-surface px-2 py-1.5 text-label">Run → Done ✓</button>
          <button type="button" data-sim="three" onClick={mutateThree} className="rounded-control border border-line bg-surface px-2 py-1.5 text-label">3 at once</button>
          <button type="button" data-sim="topic-done" onClick={finishInTopic} className="col-span-2 rounded-control border border-line bg-surface px-2 py-1.5 text-label">Topic subtask → Done ✓</button>
        </div>
      </div>

      {rail}
    </div>
  );
}

createRoot(document.getElementById("root")!).render(<StrictMode><Lab /></StrictMode>);
