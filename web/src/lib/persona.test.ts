import { describe, expect, it } from "vitest";
import { BUILTIN_LOOKS } from "./extension-wire";
import { avatarFile, BUILTIN_PERSONA, localized, lookPackages, dotFile, isBuiltinPersona, normalizePersonaChoice, personaFileURL, personaProblem, RETIRED_PERSONAS, usablePersonas, withChosenReady, type PersonaInfo } from "./persona";

const pack = (patch: Partial<PersonaInfo["manifest"]> = {}, id = "doudou"): PersonaInfo => ({
  id,
  rev: "abc123",
  bytes: 1000,
  manifest: {
    format: 1,
    id,
    name: "Sample look",
    avatar: { sizes: { "64": "avatar/64.png", "256": "avatar/256.png", "128": "avatar/128.png" } },
    dot: { size: 144, states: { idle: { file: "dot/idle.png", fps: 8 }, working: { file: "dot/working.png" } } },
    ...patch,
  },
});

describe("persona packages", () => {
  it("takes what the hub takes", () => {
    expect(personaProblem(pack())).toBeNull();
    expect(personaProblem(pack({ format: 2 }))).toBe("format 2");
    expect(personaProblem(pack({}, "persona"))).toMatch(/^id/);
    expect(BUILTIN_PERSONA).toBe("persona");
    expect(BUILTIN_LOOKS).toEqual([BUILTIN_PERSONA]);
    expect(isBuiltinPersona(BUILTIN_PERSONA)).toBe(true);
    expect(isBuiltinPersona("doudou")).toBe(false);
    expect(personaProblem({ ...pack(), id: "other" })).toMatch(/^id/);
    expect(personaProblem(pack({ id: "Bad_ID" }, "Bad_ID"))).toMatch(/^id/);
    expect(personaProblem(pack({ name: " " }))).toBe("no name");
    expect(personaProblem(pack({ avatar: { sizes: {} } }))).toBe("no avatar");
    expect(personaProblem(pack({ dot: { states: { working: { file: "dot/w.png" } } } }))).toBe("no idle dot");
    expect(personaProblem(pack({ dot: { states: { idle: { file: "../x.png" } } } }))).toMatch(/^file/);
    expect(personaProblem(pack({ dot: { states: { idle: { file: ".hidden/x.png" } } } }))).toMatch(/^file/);
    expect(personaProblem(pack({ avatar: { sizes: { "64": "/abs.png" } } }))).toMatch(/^file/);
    expect(usablePersonas([pack(), pack({ format: 9 }, "two")]).map((p) => p.id)).toEqual(["doudou"]);
    expect(usablePersonas(null)).toEqual([]);
  });

  it.each(RETIRED_PERSONAS)("reserves retired ID %s without treating it as a drawable look", (id) => {
    expect(isBuiltinPersona(id)).toBe(false);
    expect(normalizePersonaChoice(id)).toBe("persona");
    expect(personaProblem(pack({}, id))).toBe(`id ${id}`);
    expect(usablePersonas([pack({}, id), pack({}, "example-look"), pack({}, "new-look")]).map((p) => p.id)).toEqual(["example-look", "new-look"]);
  });

  it("keeps generic extension choices and defaults empty selections", () => {
    expect(normalizePersonaChoice("new-look")).toBe("new-look");
    expect(normalizePersonaChoice("")).toBe("persona");
    expect(normalizePersonaChoice("persona")).toBe("persona");
  });

  it("picks the smallest avatar that is big enough, else the largest", () => {
    const m = pack().manifest;
    expect(avatarFile(m, 40)).toBe("avatar/64.png");
    expect(avatarFile(m, 100)).toBe("avatar/128.png");
    expect(avatarFile(m, 128)).toBe("avatar/128.png");
    expect(avatarFile(m, 1000)).toBe("avatar/256.png");
  });

  it("falls back to idle's frames for a state the package lacks", () => {
    const m = pack().manifest;
    expect(dotFile(m, "working")).toBe("dot/working.png");
    expect(dotFile(m, "needs_you")).toBe("dot/idle.png");
  });

  it("puts the token and the rev in a file's address, each path part escaped", () => {
    expect(personaFileURL({ id: "doudou", rev: "r 1" }, "dot/idle.png", "jd_x&y")).toBe("/api/v1/personas/doudou/dot/idle.png?rev=r%201&token=jd_x%26y");
  });
});

describe("a look package changing revisions", () => {
  const before = [{ ...pack(), rev: "rev-egg" }, pack({}, "other")];
  const after = [{ ...pack({ about: "Updated look" }), rev: "rev-updated" }, pack({}, "other")];

  it("keeps the chosen revision until its replacement can display the updated card", () => {
    const pending = withChosenReady(after, before, "doudou", false);
    expect(pending[0].rev).toBe("rev-egg");
    expect(pending[1]).toBe(after[1]);
    const ready = withChosenReady(after, pending, "doudou", true);
    expect(ready).toBe(after);
    expect(ready[0].manifest.about).toBe("Updated look");
    expect(personaProblem(ready[0])).toBeNull();
  });
});

describe("looks (#3200)", () => {
  it("draws an extension's SVG, its dark one on a dark page, and dark PNGs over the light SVG", () => {
    const m = pack({ avatar: { sizes: { "128": "a/128.png" }, svg: "a/a.svg", dark: { svg: "a/dark.svg" } } }).manifest;
    expect(avatarFile(m, 64)).toBe("a/a.svg");
    expect(avatarFile(m, 64, true)).toBe("a/dark.svg");
    const pngDark = pack({ avatar: { sizes: { "128": "a/128.png" }, svg: "a/a.svg", dark: { sizes: { "128": "a/d128.png" } } } }).manifest;
    expect(avatarFile(pngDark, 64, true)).toBe("a/d128.png");
    expect(avatarFile(pack().manifest, 64, true)).toBe("avatar/64.png");
  });

  it("names a look in the interface language, else English, else its own", () => {
    expect(localized("极光", { en: "Aurora", ko: "오로라" }, "ko")).toBe("오로라");
    expect(localized("极光", { en: "Aurora" }, "ko")).toBe("Aurora");
    expect(localized("极光", { en: "Aurora" }, "zh-Hans")).toBe("极光");
    expect(localized("极光", undefined, "en")).toBe("极光");
  });

  it("takes the packages of the looks, not the built-in ones", () => {
    const got = lookPackages([
      { id: "persona", source: "builtin", name: "Mochi", app_icon: "persona" },
      { id: "doudou", source: "extension", name: "Sample look", app_icon: "unsupported-icon", rev: "abc123", manifest: pack().manifest },
    ]);
    expect(got.map((p) => p.id)).toEqual(["doudou"]);
    expect(isBuiltinPersona("doudou")).toBe(false);
  });
});
