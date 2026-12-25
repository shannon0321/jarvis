import { describe, expect, it } from "vitest";
import { href, parse } from "./router";

describe("Persona is the front door (#1239)", () => {
  it("opens the main conversation at / and at the old /persona and /persona links", () => {
    expect(parse("/")).toEqual({ name: "persona" });
    expect(parse("/persona")).toEqual({ name: "persona" });
    expect(href({ name: "persona" })).toBe("/");
  });

  it("opens the main conversation for the links of other conversations, the new-chat page and the history page", () => {
    expect(parse("/persona/abc")).toEqual({ name: "persona" });
    expect(parse("/persona/abc", "?machine=mac&manager=m")).toEqual({ name: "persona" });
    expect(parse("/persona/new")).toEqual({ name: "persona" });
    expect(parse("/history")).toEqual({ name: "persona" });
    expect(parse("/history/inbox")).toEqual({ name: "persona" });
  });

  it("keeps the message a link lands on", () => {
    expect(parse("/persona/abc", "?at=i1")).toEqual({ name: "persona", at: "i1" });
    expect(href({ name: "persona", at: "i1" })).toBe("/?at=i1");
    expect(parse("/", "?at=i1")).toEqual({ name: "persona", at: "i1" });
  });

  it("reads the extension cards at /overview; an unknown path says it is no page (web usability audit item 42)", () => {
    expect(parse("/overview")).toEqual({ name: "home" });
    expect(href({ name: "home" })).toBe("/overview");
    expect(parse("/no-such-page")).toEqual({ name: "not-found", path: "/no-such-page" });
  });

  it("keeps the other links and drops removed routes", () => {
    expect(parse("/s/mac/abc")).toEqual({ name: "session", mid: "mac", sid: "abc" });
    expect(parse("/outbox")).toEqual({ name: "not-found", path: "/outbox" });
    expect(parse("/machines/mac")).toEqual({ name: "machine", mid: "mac" });
    expect(parse("/inbox/x")).toEqual({ name: "not-found", path: "/inbox/x" });
  });
});

describe("an extension's page (docs/extensions/extensions.md「UI slots」 nav_page)", () => {
  it("has its own link", () => {
    expect(parse("/extension/example-gateway/usage")).toEqual({ name: "extension", extension: "example-gateway", ui: "usage" });
    expect(href({ name: "extension", extension: "a b", ui: "c/d" })).toBe("/extension/a%20b/c%2Fd");
    expect(parse(href({ name: "extension", extension: "a b", ui: "c/d" }))).toEqual({ name: "extension", extension: "a b", ui: "c/d" });
    expect(parse("/extension/only-one")).toEqual({ name: "not-found", path: "/extension/only-one" });
  });
});
