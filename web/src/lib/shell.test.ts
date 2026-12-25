import { describe, expect, it } from "vitest";
import { href, parse } from "./router";
import { unreachable } from "./shell";

describe("unreachable: 离线 instead of loading forever", () => {
  it("shows once the socket gives up before anything loaded, and stays through a retry", () => {
    expect(unreachable(false, "connecting", false)).toBe(false);
    expect(unreachable(false, "offline", false)).toBe(true);
    expect(unreachable(true, "connecting", false)).toBe(true);
    expect(unreachable(true, "online", false)).toBe(false);
  });
  it("never once loaded: a later drop keeps the page (the small banner says so)", () => {
    expect(unreachable(false, "offline", true)).toBe(false);
    expect(unreachable(true, "offline", true)).toBe(false);
  });
});

describe("the removed Agents list page's route", () => {
  it("opens To-dos, apart from archived agents and a personal agent's /a/<id>", () => {
    expect(parse("/agents")).toEqual({ name: "todos" });
    expect(parse("/agents/")).toEqual({ name: "todos" });
    expect(href(parse("/agents"))).toBe("/todos");
    expect(parse("/agents/archived")).toEqual({ name: "agent-archives" });
    expect(href({ name: "agent-archives" })).toBe("/agents/archived");
    expect(parse("/a")).toEqual({ name: "agents", id: undefined });
    expect(parse("/a/x1")).toEqual({ name: "agents", id: "x1" });
  });
});
