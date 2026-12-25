// @vitest-environment jsdom
import { act } from "react";
import { createRoot } from "react-dom/client";
import { expect, it, vi } from "vitest";

vi.hoisted(() => {
  (globalThis as Record<string, unknown>).matchMedia = () => ({ matches: false, addEventListener() {}, removeEventListener() {} });
});
vi.mock("./api", async (importOriginal) => ({ ...await importOriginal<typeof import("./api")>(), adminApi: () => new Promise(() => {}), getMesh: () => new Promise(() => {}) }));
vi.mock("./pages/Overview", () => ({ OverviewPage: () => <main>overview</main> }));
vi.mock("./pages/Machines", () => ({ Machines: () => <main>machines</main> }));

const { Shell } = await import("./Shell");
const { navigate } = await import("./router");
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

it("stays on the screen when the page changes, in a browser whose scroll answers with a promise too", () => {
  Element.prototype.scrollIntoView = () => Promise.resolve() as unknown as void;
  history.replaceState(null, "", "/admin");
  const host = document.body.appendChild(document.createElement("div")), root = createRoot(host);
  act(() => root.render(<Shell hubName="Example" onLogout={() => {}} />));
  expect(host.textContent).toContain("overview");
  act(() => navigate("machines"));
  expect(host.querySelector("main")?.textContent).toBe("machines");
  act(() => root.unmount());
});
