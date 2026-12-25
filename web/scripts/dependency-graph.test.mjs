import { mkdtempSync, mkdirSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { expect, it } from "vitest";
import ts from "typescript";
import { boundaryViolations, checkArchitecture, layerViolations, mainComparisons, readDependencyGraph, runtimeCycles, staticImports, uncheckedAssertions } from "./dependency-graph.mjs";

it("distinguishes eager imports and re-exports from explicit type imports and lazy loading", () => {
  const source = ts.createSourceFile("fixture.ts", `
    import "./effects";
    import type { Type } from "./type";
    import { type Only } from "./mixed-type";
    import { value, type Other } from "./value";
    export { type Alias } from "./type-export";
    export { other, type Shape } from "./value-export";
    export * from "./barrel";
    export type * from "./type-barrel";
    const lazy = () => import("./lazy");
    import compatible = require("./compatible");
  `, ts.ScriptTarget.Latest);
  expect(staticImports(source)).toEqual(["./effects", "./value", "./value-export", "./barrel", "./compatible"]);
});

it("resolves aliases, extensionless imports and re-exports before finding runtime cycles", () => {
  const root = mkdtempSync(join(tmpdir(), "persona-web-graph-"));
  function file(name, source) {
    const path = join(root, name);
    mkdirSync(dirname(path), { recursive: true });
    writeFileSync(path, source);
  }
  try {
    file("tsconfig.json", JSON.stringify({
      compilerOptions: { module: "ESNext", moduleResolution: "bundler", paths: { "@parts/*": ["./src/parts/*"] } },
    }));
    file("src/entry.ts", 'export { row } from "@parts/row";');
    file("src/parts/row.tsx", 'import { entry } from "../entry.js"; export const row = entry;');
    file("src/isolated.ts", 'import "./isolated";');
    file("src/lazy.ts", 'const entry = () => import("./entry");');
    file("src/parts/fixture.test.ts", 'import "./fixture.test";');
    file("src/showcase/demo.ts", 'import "./demo";');
    const graph = readDependencyGraph(root);
    expect([...graph.get("src/entry.ts")]).toEqual(["src/parts/row.tsx"]);
    expect([...graph.get("src/lazy.ts")]).toEqual([]);
    expect(graph.has("src/parts/fixture.test.ts")).toBe(false);
    expect(graph.has("src/showcase/demo.ts")).toBe(false);
    expect(runtimeCycles(graph)).toEqual([["src/entry.ts", "src/parts/row.tsx"], ["src/isolated.ts"]]);
  } finally {
    rmSync(root, { recursive: true, force: true });
  }
});

it("rejects each forbidden dependency layer while allowing domain clients and composition", () => {
  const graph = new Map([
    ["src/lib/api.ts", new Set(["src/lib/credential-epoch.ts", "src/ui/atoms.tsx"])],
    ["src/lib/turn-segments.ts", new Set(["src/lib/turn-usage.ts", "src/lib/store.ts"])],
    ["src/ui/stream/throttle.ts", new Set(["src/ui/stream/idle.ts", "src/views/chat/ChatView.tsx"])],
    ["src/ui/atoms.tsx", new Set(["src/ui/icons.tsx", "src/lib/api.ts"])],
    ["src/views/chat/ChatView.tsx", new Set(["src/ui/atoms.tsx", "src/lib/store.ts", "src/lib/turn-segments.ts"])],
  ]);
  expect(layerViolations(graph)).toEqual([
    { layer: "transport", from: "src/lib/api.ts", to: "src/ui/atoms.tsx" },
    { layer: "domain model", from: "src/lib/turn-segments.ts", to: "src/lib/store.ts" },
    { layer: "UI primitive", from: "src/ui/stream/throttle.ts", to: "src/views/chat/ChatView.tsx" },
    { layer: "UI primitive", from: "src/ui/atoms.tsx", to: "src/lib/api.ts" },
  ]);
});

it("checks lazy boundaries through intermediate modules and keeps models below the views", () => {
  const chat = "src/views/chat/ChatView.tsx";
  const header = "src/views/chat/ChatHeader.tsx";
  const panel = "src/views/session/TerminalPanel.tsx";
  const review = "src/lib/session-review.ts";
  const model = "src/lib/turn-input.ts";
  const graph = new Map([
    [chat, new Set([header])],
    [header, new Set([panel, review])],
    [panel, new Set([review])],
    [model, new Set(["src/lib/store.ts"])],
    ["src/lib/session-list.ts", new Set([header])],
  ]);
  expect(layerViolations(graph)).toEqual([
    { layer: "deferred chat feature", from: header, to: panel },
    { layer: "deferred chat feature", from: header, to: review },
    { layer: "deferred chat feature", from: panel, to: review },
    { layer: "domain model", from: model, to: "src/lib/store.ts" },
    { layer: "library", from: "src/lib/session-list.ts", to: header },
  ]);
  graph.delete(header);
  expect(layerViolations(graph).some(({ layer }) => layer === "deferred chat feature")).toBe(false);
});

it("rejects reverse dependencies across the library, shared UI, and view boundaries", () => {
  const graph = new Map([
    ["src/lib/outbox.ts", new Set(["src/lib/toast.ts", "src/ui/atoms.tsx"])],
    ["src/ui/ReplyImages.tsx", new Set(["src/ui/ImageViewer.tsx", "src/views/chat/ChatImageViewer.tsx"])],
    ["src/lib/chat-lines.ts", new Set(["src/lib/store-sessions.ts"])],
  ]);
  expect(layerViolations(graph)).toEqual([
    { layer: "library", from: "src/lib/outbox.ts", to: "src/ui/atoms.tsx" },
    { layer: "shared UI", from: "src/ui/ReplyImages.tsx", to: "src/views/chat/ChatImageViewer.tsx" },
    { layer: "domain model", from: "src/lib/chat-lines.ts", to: "src/lib/store-sessions.ts" },
  ]);
});

it("keeps the production web graph free of runtime cycles, forbidden imports and unchecked casts", () => {
  const { modules, cycles, violations, casts } = checkArchitecture();
  expect(modules).toBeGreaterThan(0);
  expect(cycles).toEqual([]);
  expect(violations).toEqual([]);
  expect(casts).toEqual([]);
}, 30_000); // one parse of every production module, which outlasts the default deadline under the full parallel suite

it("distinguishes chained casts and any from guards, const assertions and comments", () => {
  const source = ts.createSourceFile("example.ts", ["const a = (v as unknown) as Message", "const b = v as any", "const c = <Message><unknown>v",
    "const d = { kind: 'item' } as const", "// x as any", "if (valid(v)) send(v)"].join("\n"), ts.ScriptTarget.Latest);
  expect(uncheckedAssertions(source)).toEqual([1, 2, 3]);
});

it("keeps deferred modules out of a root's eager graph, eager ones in it, and fails a stale rule", () => {
  const graph = new Map([
    ["src/page.tsx", new Set(["src/row.tsx"])],
    ["src/row.tsx", new Set(["src/viewer.tsx"])],
    ["src/viewer.tsx", new Set()],
    ["src/leaf.ts", new Set(["src/row.tsx"])],
    ["src/card.tsx", new Set()],
  ]);
  expect(boundaryViolations(graph, [
    { name: "viewer", roots: ["src/page.tsx"], deferred: ["src/viewer.tsx"], eager: ["src/row.tsx", "src/card.tsx"] },
    { name: "leaf", roots: ["src/leaf.ts"], alone: true },
    { name: "gone", roots: ["src/page.tsx"], deferred: ["src/removed.tsx"] },
  ])).toEqual([
    { layer: "viewer", from: "src/row.tsx", to: "src/viewer.tsx" },
    { layer: "viewer", from: "src/page.tsx", to: "src/card.tsx", kind: "eager" },
    { layer: "leaf", from: "src/leaf.ts", to: "src/row.tsx" },
    { layer: "gone", from: "rule", to: "src/removed.tsx", kind: "stale" },
  ]);
  graph.get("src/row.tsx").clear();
  graph.get("src/page.tsx").add("src/card.tsx");
  expect(boundaryViolations(graph, [{ name: "viewer", roots: ["src/page.tsx"], deferred: ["src/viewer.tsx"], eager: ["src/card.tsx"] }])).toEqual([]);
});

it("keeps all shared UI below transport, including non-primitive renderers", () => {
  const from = "src/ui/Media.tsx";
  const targets = ["src/lib/api.ts", "src/lib/store.ts", "src/lib/store-state.ts"];
  expect(layerViolations(new Map([[from, new Set(targets)]]))).toEqual(targets.map((to) => ({ layer: "shared UI", from, to })));
});

it("keeps optional pages and dialogs behind their entry points even through re-exports", () => {
  const graph = new Map([
    ["src/App.tsx", new Set(["src/shared.ts"])],
    ["src/shared.ts", new Set(["src/views/inbox/InboxPage.tsx"])],
    ["src/views/assistant/Tasks.tsx", new Set(["src/lib/task-wait.ts"])],
    ["src/views/settings/Connections.tsx", new Set(["src/views/settings/A2AAddLeaseDialog.tsx"])],
  ]);
  expect(layerViolations(graph).map(({ layer }) => layer)).toEqual([
    "secondary route", "optional task detail", "connection setup",
  ]);
});

it("finds a view that decides by itself which conversation is Main", () => {
  const source = ts.createSourceFile("fixture.tsx", `
    const a = state.assistant?.main === sid;
    const b = sid !== assistant.main;
    const c = isMainSession(assistant, sid);
    const d = assistant?.main ? open(assistant.main) : undefined;
    const e = layout.main === sid;
  `, ts.ScriptTarget.Latest, false, ts.ScriptKind.TSX);
  expect(mainComparisons(source)).toEqual([2, 3]);
});
