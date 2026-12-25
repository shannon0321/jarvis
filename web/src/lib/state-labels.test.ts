// @vitest-environment node
// One set of state names on the web (#3415): the words live in lib-state-labels.json, and no other namespace defines a
// state name again or brings back one of the old variants (Waiting for you / In progress / To review / Mark all as read…).
import { readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { beforeAll, describe, expect, it } from "vitest";
import { initI18n } from "../i18n";
import { markAllSeenLabel, STATE_LABEL, stateCount, stateName, type StateName } from "./state-labels";

const ZH = join(__dirname, "../i18n/locales/zh-Hans");

/** The names only an agent's or a task's state has (lib-state-labels.json). Done, Unknown, Interrupted, Needs you
 *  (entry name) and Waiting for your reply (row status) also appear across surfaces, so they are not checked here. */
const NAMES = ["工作中", "完成未看", "已看", "未运行", "等待中", "刚做完待看", "做完待看", "待跟进", "全部标为已看", "中断了，任务还没完成", "已中断，任务已完成",
  "暂停中（不需要你）"];

/** Names a page used before #3415 or before the plain-language copy unification. */
const OLD = ["需要你", "待你回复", "意外终止", "等你", "在做", "待查看", "做完", "做完了", "做完了，还没看", "停着", "等你处理", "需要你处理", "正在工作", "待回答", "全部标为已读",
  // the five words a wait had before it was one state: 等待中, with what it waits for in its line (lib/waits.ts)
  "待唤醒", "后台等待中", "等前置任务", "等外部", "等后台任务", "等合入 / 部署", "等自动重试"];

/** The same word meaning something else: a file on its way, and a step of Main's own work that waits for its turn. */
const OTHER_MEANING = new Set<string>(["chat-composer.file_waiting", "lib-tasks.state_waiting"]);

function others(): [string, string][] {
  const out: [string, string][] = [];
  for (const f of readdirSync(ZH).filter((f) => f.endsWith(".json") && f !== "lib-state-labels.json")) {
    const ns = f.replace(/\.json$/, "");
    for (const [k, v] of Object.entries(JSON.parse(readFileSync(join(ZH, f), "utf8")) as Record<string, string>)) out.push([`${ns}.${k}`, v]);
  }
  return out;
}

describe("state names", () => {
  beforeAll(() => initI18n("zh-Hans"));

  it("are the unified plain-language state labels", () => {
    expect(STATE_LABEL).toEqual({ needs_you: "要你处理", working: "工作中", unread: "完成未看", idle: "已看", offline: "未运行", unknown: "未知" });
    const names: Record<StateName, string> = {
      needs_you: "要你处理", working: "工作中", unread: "完成未看", idle: "已看", offline: "未运行", unknown: "未知",
      waiting: "等待中", awaits_reply: "等你回复", just_finished: "刚做完待看", unopened: "做完待看", done: "已完成", interrupted: "中断了", follow_up: "待跟进", not_started: "未开始", failed: "没开起来",
      ended_unexpectedly: "中断了，任务还没完成",
      ended_unexpectedly_done: "已中断，任务已完成",
    };
    for (const [s, name] of Object.entries(names)) expect(stateName(s as StateName)).toBe(name);
    expect(stateCount("needs_you", 2)).toBe("2 个要你处理");
    expect(stateCount("unread", 1)).toBe("1 个完成未看");
    expect(markAllSeenLabel()).toBe("全部标为已看");
    expect(markAllSeenLabel(3)).toBe("全部标为已看（3）");
  });

  it("are defined once: no other text is just a state name, old or new", () => {
    const words = new Set([...NAMES, ...OLD]);
    // the counts too: "3 need you"
    for (const n of NAMES) words.add(`{count} 个${n}`);
    const again = others().filter(([key, v]) => words.has(v) && !OTHER_MEANING.has(key)).map(([key, v]) => `${key}: ${v}`);
    expect(again, "take these from lib/state-labels.ts").toEqual([]);
  });

  it("say 已看 in a sentence about marking seen, never 已读", () => {
    const read = others().filter(([, v]) => /标为已读/.test(v)).map(([key]) => key);
    expect(read).toEqual([]);
  });
});
