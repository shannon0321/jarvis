// @vitest-environment jsdom
// Sidebar section headings: folded and large open folders carry the quiet amber mark when an Agent inside waits for the owner,
// and working counts stay in the heading's tooltip and spoken label without adding a visible badge.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { initI18n, SOURCE_LANG, t } from "../i18n";
import { Section } from "./SidebarSection";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let host: HTMLDivElement, root: Root;

beforeEach(() => {
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
});

afterEach(async () => {
  act(() => root.unmount());
  host.remove();
  await initI18n(SOURCE_LANG);
});

const render = (props: Partial<Parameters<typeof Section>[0]> = {}) =>
  act(async () => {
    root.render(
      <Section
        icon="folder"
        title="persona"
        n={14}
        label={t("sidebar.agent_count", { count: props.n ?? 14 })}
        folded={false}
        onToggle={() => {}}
        {...props}
      >
        {() => <div data-body>rows</div>}
      </Section>,
    );
  });

const heading = () => host.querySelector<HTMLButtonElement>("[data-group-heading]")!;
const asksMark = () => host.querySelector<HTMLElement>("[data-group-asks]");

describe("SidebarSection", () => {
  it("shows the quiet amber mark on a large open folder (n > 12) when asks > 0, and omits it on small open folders (n <= 12)", async () => {
    await render({ n: 12, asks: 1, folded: false });
    expect(asksMark()).toBeNull();

    await render({ n: 13, asks: 2, folded: false });
    const mark = asksMark()!;
    expect(mark).not.toBeNull();
    expect(mark.querySelector('[data-state="needs_you"]')).not.toBeNull();
    expect(mark.textContent).toBe("2 个 Agent 在等你");
    expect(mark.title).toBe("2 个 Agent 在等你");

    // A small folder still shows the mark once folded.
    await render({ n: 4, asks: 1, folded: true });
    expect(asksMark()?.textContent).toBe("1 个 Agent 在等你");
  });

  it("does not duplicate the amber mark on an open computer heading, and keeps it when folded", async () => {
    await render({ icon: "server", title: "Dev box", reach: "here", n: 28, asks: 2, folded: false });
    expect(asksMark()).toBeNull();

    await render({ icon: "server", title: "Dev box", reach: "here", n: 28, asks: 2, folded: true });
    expect(asksMark()?.textContent).toBe("2 个 Agent 在等你");
  });

  it("reports working and earlier counts in tooltip and sr-only label in both languages without adding visible badges", async () => {
    await render({ n: 28, working: 18, asks: 2, folded: false });
    const btn = heading();
    expect(btn.title.split("\n")).toEqual(["persona", "28 个 Agent · 18 个工作中", "2 个 Agent 在等你"]);
    const count = btn.querySelector(".tabular-nums")!;
    expect(count.querySelector("[aria-hidden]")!.textContent).toBe("28");
    expect(count.querySelector(".sr-only")!.textContent).toBe("28 个 Agent · 18 个工作中");
    // Only the quiet amber mark and the count stand visually on the right edge; working stays in tooltip/sr-only.
    const visibleRight = [...btn.querySelectorAll(":scope > span:last-child > :not(.sr-only)")].map((el) =>
      [...el.childNodes].filter((node) => !(node instanceof HTMLElement && node.classList.contains("sr-only"))).map((node) => node.textContent).join(""),
    );
    expect(visibleRight).toEqual(["", "28"]);

    await render({ n: 23, working: 15, earlier: 17, asks: 0, folded: false });
    expect(heading().title.split("\n")).toEqual(["persona", "23 个 Agent · 15 个工作中 · 更早 17"]);
    expect(heading().querySelector(".tabular-nums .sr-only")!.textContent).toBe("23 个 Agent · 15 个工作中 · 更早 17");

    await render({ n: 6, working: 0, earlier: 0, asks: 0, folded: false });
    expect(heading().title.split("\n")).toEqual(["persona", "6 个 Agent"]);

    await initI18n("en");
    await render({ n: 28, working: 18, earlier: 10, asks: 2, folded: false });
    expect(heading().title.split("\n")).toEqual(["persona", "28 agents · 18 working · Earlier 10", "2 Agents wait for you"]);
    expect(heading().querySelector(".tabular-nums .sr-only")!.textContent).toBe("28 agents · 18 working · Earlier 10");
  });
});
