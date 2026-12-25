// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  window.matchMedia ??= ((media: string) => ({ matches: false, media, addEventListener() {}, removeEventListener() {} })) as typeof window.matchMedia;
});
import { setCsrf, setTransport } from "../api";
import { Peers } from "./Peers";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
let host: HTMLDivElement, root: Root;
const answers = new Map<string, () => void>();
const flush = async () => { for (let i = 0; i < 8; i++) await act(async () => { await new Promise((r) => setTimeout(r, 0)); }); };
const hub = (id: string) => ({ hub_id: id, name: `Hub ${id}`, addresses: [`https://${id}.example.com`], fp: `print-of-${id}` });
const press = async (all: Iterable<HTMLButtonElement>, label: string, at = 0) => { await act(async () => [...all].filter((b) => b.textContent?.trim() === label)[at].click()); await flush(); };
const answer = async (id: string) => { await act(async () => answers.get(id)!()); await flush(); };

beforeEach(() => {
  setCsrf("tok");
  setTransport(async (path, init) => {
    const reply = (body: unknown) => new Response(JSON.stringify(body), { status: 200 });
    if (!path.endsWith("/peers/probe")) return reply({ peers: [], discovered: [hub("a"), hub("b")] });
    const id = new URL((JSON.parse(String(init.body)) as { address: string }).address).hostname.split(".")[0];
    return new Promise<Response>((resolve) => answers.set(id, () => resolve(reply({ ...hub(id), tls_port: 443 }))));
  });
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  document.body.innerHTML = "";
  setTransport((path, init) => fetch(path, init));
  setCsrf("");
});

it("shows the fingerprint of the hub that is being linked, not of the one looked at before", async () => {
  await act(async () => root.render(<Peers />));
  await flush();
  await press(host.querySelectorAll("button"), "互联…", 0);
  await press(document.querySelectorAll('[role="dialog"] button'), "取消");
  await press(host.querySelectorAll("button"), "互联…", 1);
  await answer("b");
  await answer("a");
  const dialog = [...document.querySelectorAll('[role="dialog"]')].at(-1)!.textContent;
  expect(dialog).toContain("print-of-b");
  expect(dialog).not.toContain("print-of-a");
});
