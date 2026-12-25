// @vitest-environment jsdom
// Every modal stands on one level and the last one opened is on top: ⌘K over an open picture is over it, not under it.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  window.matchMedia ??= ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;
});
import { Palette } from "../views/Palette";
import { MissionProvider } from "../views/cockpit/mission-context";
import { Dialog } from "./atoms";
import { ImageViewer } from "./ImageViewer";
import { MermaidViewer } from "./MermaidViewer";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let host: HTMLDivElement;
let root: Root;
beforeEach(() => { vi.stubGlobal("fetch", async () => Response.json({})); host = document.createElement("div"); document.body.append(host); root = createRoot(host); });
afterEach(() => { act(() => root.unmount()); host.remove(); vi.unstubAllGlobals(); });

const layer = (el: Element | null | undefined) => {
  for (let at = el; at; at = at.parentElement) { const z = /(?:^| )z-(?:\[)?(\d+)/.exec(at.getAttribute("class") ?? ""); if (z && /(?:^| )fixed /.test(at.getAttribute("class")!)) return { at, z: Number(z[1]) }; }
  throw new Error("no layer");
};

it.each([
  ["a picture", () => <ImageViewer images={[{ id: "shot", src: "data:,", name: "shot.png" }]} start={0} onClose={() => {}} />],
  ["a diagram", () => <MermaidViewer svg="<svg/>" onClose={() => {}} />],
])("over %s", async (_, Viewer) => {
  const draw = async (over: boolean) => { await act(async () => root.render(<MissionProvider><Viewer />{over && <><Palette open onClose={() => {}} onNewAgent={() => {}} route={{ name: "persona" }} /><Dialog open onClose={() => {}} title="Rename">x</Dialog></>}</MissionProvider>)); };
  await draw(false);
  const viewer = layer(document.querySelector('[role="dialog"]'));
  await draw(true);
  const over = [...document.querySelectorAll('[role="dialog"]')].map(layer).filter(({ at }) => at !== viewer.at);
  expect(over).toHaveLength(2);
  for (const { at, z } of over) {
    expect(z).toBeGreaterThanOrEqual(viewer.z);
    expect(viewer.at.compareDocumentPosition(at) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  }
});
