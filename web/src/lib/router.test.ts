import { describe, expect, it } from "vitest";
import { linkRoute } from "./links";
import { routeAfterSwitch, sidebarActiveKey } from "./persona-nav";
import { href, isConversation, parse, routePath, showsSession, type Route } from "./router";

describe("agent addresses", () => {
  it("identifies the same session at its own address and in a tab", () => {
    const session = parse("/s/mac/s1");
    expect(session).toEqual({ name: "session", mid: "mac", sid: "s1" });
    expect(href(session)).toBe("/s/mac/s1");
    expect(showsSession(session, "mac", "s1")).toBe(true);
    expect(showsSession(parse("/t/mac/space/slot/s1"), "mac", "s1")).toBe(true);
    expect(showsSession(parse("/s/mac/s2"), "mac", "s1")).toBe(false);
    expect(showsSession(parse("/t/other/space/slot/s1"), "mac", "s1")).toBe(false);
    expect(showsSession(parse("/t/mac/space/slot"), "mac", "s1")).toBe(false);
    expect(showsSession(parse("/todos"), "mac", "s1")).toBe(false);
  });

  it("escapes individual tab segments and round-trips with and without a pane", () => {
    const tab: Route = { name: "tab", mid: "my mac", space: "dir:/a b", slot: "s/1" };
    expect(href(tab)).toBe("/t/my%20mac/dir%3A%2Fa%20b/s%2F1");
    expect(parse(href(tab))).toEqual(tab);
    const pane = { ...tab, slot: "w1:t2", sid: "a1f3" };
    expect(parse(href(pane))).toEqual(pane);
  });

  it("preserves explicit terminal and chat views without adding a default", () => {
    const session = parse("/s/m/a", "?view=term");
    expect(session).toEqual({ name: "session", mid: "m", sid: "a", view: "term" });
    expect(href(session)).toBe("/s/m/a?view=term");
    expect(parse("/s/m/a", "?x=1&view=term")).toEqual(session);
    expect(parse("/s/m/a", "?view=shell")).toEqual({ name: "session", mid: "m", sid: "a" });
    const tab = parse("/t/m/w1/w1%3At2/a", "?view=chat");
    expect(tab).toEqual({ name: "tab", mid: "m", space: "w1", slot: "w1:t2", sid: "a", view: "chat" });
    expect(href(tab)).toBe("/t/m/w1/w1%3At2/a?view=chat");
  });

  it("keeps an undecodable segment without blocking valid escapes", () => {
    expect(parse("/s/m/%E0%A4%A")).toEqual({ name: "session", mid: "m", sid: "%E0%A4%A" });
    expect(parse("/s/my%20mac/%ZZ")).toEqual({ name: "session", mid: "my mac", sid: "%ZZ" });
    expect(parse("/persona/%ZZ")).toEqual({ name: "persona" });
  });
});

it("opens a request by its own id without inventing a session", () => {
  const request = parse("/requests/request-one");
  expect(request).toEqual({ name: "request", id: "request-one" });
  expect(showsSession(request, "example-computer", "")).toBe(false);
});

describe("assistant links", () => {
  it.each(["/persona", "/j"])("opens %s session links but writes only the main address", (prefix) => {
    const route = parse(`${prefix}/session%20id`);
    expect(route).toEqual({ name: "persona" });
    expect(href(route)).toBe("/");
    expect(parse(`${prefix}/new`)).toEqual({ name: "persona" });
    const origin = "https://hub.example.com";
    expect(linkRoute(`${origin}${prefix}/session`, false, origin)).toEqual({ kind: "conversation", sid: "session" });
  });

  it("carries the message anchor but drops the legacy machine and session", () => {
    const route = parse("/persona/c1", "?machine=server&at=i1%230");
    expect(route).toEqual({ name: "persona", at: "i1#0" });
    expect(href(route)).toBe("/?at=i1%230");
    expect(parse("/persona")).toEqual({ name: "persona" });
  });
});

it("keeps unknown, incomplete and removed addresses on the not-found page", () => {
  const unknown = parse("/foo-bar-unknown");
  expect(unknown).toEqual({ name: "not-found", path: "/foo-bar-unknown" });
  expect(routePath(unknown)).toBe("/foo-bar-unknown");
  expect(parse("/foo", "?x=1")).toEqual({ name: "not-found", path: "/foo?x=1" });
  expect(parse("/foo", "x=1")).toEqual({ name: "not-found", path: "/foo?x=1" });
  for (const path of ["/s/mac", "/t/mac/space", "/requests", "/space/mac", "/extension/x", "/inbox/nope", "/subscriptions"]) {
    expect(parse(path).name, path).toBe("not-found");
  }
});

it("recognizes the main pages and their detail addresses", () => {
  expect(parse("/")).toEqual({ name: "persona" });
  expect(parse("/overview")).toEqual({ name: "home" });
  for (const path of ["/todos", "/settings", "/machines", "/machines/nope", "/a", "/a/nope", "/agents", "/agents/archived", "/history", "/routines", "/assistant", "/terminal", "/plugin/x/y"]) {
    expect(parse(path).name, path).not.toBe("not-found");
  }
});

it("opens the main conversation for the addresses of the removed History page, and its own page for a session it had open", () => {
  for (const query of ["", "?view=sessions", "?view=other"]) expect(parse("/terminal", query), query).toEqual({ name: "persona" });
  expect(parse("/terminal/mac/pane%3Aw1%3Ap2", "?view=sessions")).toEqual({ name: "terminal", mid: "mac", id: "pane:w1:p2" });
  expect(href(parse("/s/mac/s1", "?view=term&work=1"))).toBe("/s/mac/s1?view=term");
  expect(href(parse("/t/mac/project/tab/s1", "?work=1&at=m1"))).toBe("/t/mac/project/tab/s1?at=m1");
});

it("round-trips the inbox address", () => {
  expect(parse("/inbox")).toEqual({ name: "inbox" });
  expect(href({ name: "inbox" })).toBe("/inbox");
});

it("canonicalizes old collaboration links without forwarding unrelated parameters", () => {
  expect(href(parse("/outbox", "view=a2a"))).toBe("/todos?view=external");
  expect(href(parse("/outbox", "task=xa2a_1&action=ignored"))).toBe("/todos?view=external&task=xa2a_1");
  expect(href(parse("/outbox/a2a/", "task=todo%3Atodo_7"))).toBe("/todos?id=todo_7");
  expect(parse("/outbox/a2a")).toEqual({ name: "todos", view: "external" });
  expect(parse("/todos", "view=external&task=xa2a_old")).toEqual({ name: "todos", view: "external", task: "xa2a_old" });
  expect(href(parse("/outbox/a2a", "task=xa2a_bad%2Fpath"), "/base")).toBe("/base/todos?view=external");
  expect(href(parse("/todos", "id=todo_7&action=edit"))).toBe("/todos?id=todo_7");
});

it("opens a shared chat at its own address, as a conversation", () => {
  const chat = parse("/chat/room_1");
  expect(parse("/rooms/room_1")).toEqual(chat);
  expect(linkRoute("/rooms/room_1")).toEqual({ kind: "page", path: "/rooms/room_1" });
  expect(chat).toEqual({ name: "chat", id: "room_1" });
  expect([routePath(chat), isConversation(chat), sidebarActiveKey(chat), routeAfterSwitch(chat)]).toEqual(["/chat/room_1", true, "c:room_1", { name: "persona" }]);
  expect(parse("/chat").name).toBe("not-found");
});
