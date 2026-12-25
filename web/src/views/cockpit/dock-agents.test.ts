import { expect, it } from "vitest";
import { lettersOf } from "./dock-agents";

const named = (...names: string[]) => names.map((name) => ({ key: name, name }));
const letters = (...names: string[]) => [...lettersOf(named(...names)).values()];

it("gives each Agent a letter no other has, and drops what two names begin with alike", () => {
  expect(letters("对账报表 Agent", "导出修复 Agent", "账单页面 Agent", "账单导出 Agent")).toEqual(["对", "导", "页", "出"]);
  expect(letters("Billing page", "Billing export", "Search")).toEqual(["P", "E", "S"]);
  expect(letters("agent-1", "agent-2")).toEqual(["1", "2"]);
});

it("takes only whole words as alike, and never the whole name", () => {
  expect(letters("Release", "Review")).toEqual(["R", "E"]);
  expect(letters("Export", "Exports")).toEqual(["E", "X"]);
  expect([...lettersOf([{ key: "a", name: "归档" }, { key: "b", name: "归档" }]).values()]).toEqual(["归", "档"]);
});

it("has something to show for a name with no letter", () => {
  expect(letters("—", "🚀 Deploy")).toEqual(["·", "D"]);
});

it("keeps an Agent's letter while it is listed, whoever comes and goes", () => {
  const first = lettersOf(named("账单页面", "搜索上线"));
  expect([...first.values()]).toEqual(["账", "搜"]);
  expect([...lettersOf(named("账单导出", "账单页面"), first).entries()]).toEqual([["账单导出", "导"], ["账单页面", "账"]]);
});
