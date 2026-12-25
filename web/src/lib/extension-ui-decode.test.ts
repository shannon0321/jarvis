import { afterEach, expect, it, vi } from "vitest";
import { actUI, applyBadge, outcome, readView, seriesColors, tableRows, uiPlaces } from "./extension-ui";
import { readBadgeEvent } from "./extension-ui-places";

afterEach(() => vi.unstubAllGlobals());

function reply(body: unknown) {
  vi.stubGlobal("localStorage", { getItem: () => null });
  vi.stubGlobal("fetch", async () => new Response(JSON.stringify(body)));
}

it("keeps legacy place names and future placements beside the known slots", async () => {
  reply({ ui: [
    { plugin: "sample", plugin_name: "Sample extension", id: "summary", title: "Summary", placement: "nav_page" },
    { extension: "current", plugin: "sample", id: "extra", title: "Extra", placement: "future_slot", group: { id: "general", title: "General" } },
    null,
  ] });
  const places = await uiPlaces("");
  expect(places).toEqual([
    { extension: "sample", extension_name: "Sample extension", id: "summary", title: "Summary", placement: "nav_page" },
    { extension: "current", id: "extra", title: "Extra", placement: "future_slot", group: { id: "general", title: "General" } },
  ]);
  const oldBadge = readBadgeEvent({ plugin: "sample", id: "summary", badge: { text: "3", tone: "future_tone" } });
  expect(oldBadge && applyBadge(places, oldBadge)[0].badge).toEqual({ text: "3", tone: "future_tone" });
  const clear = readBadgeEvent({ extension: "sample", id: "summary", badge: null });
  expect(clear && oldBadge && applyBadge(applyBadge(places, oldBadge), clear)[0].badge).toBeNull();
  expect(readBadgeEvent({ plugin: "sample", id: "summary", invalidate: true })).toBeUndefined();
  expect(readBadgeEvent({ plugin: "sample", id: 1, badge: { text: "3" } })).toBeUndefined();
});

it("reads legacy push state, file lines, and only keyed known replacements from the HTTP action", async () => {
  reply({
    push: { state: { page: 2 } },
    pop: true,
    lines: { path: "test.txt", side: "new", start: 4, lines: ["alpha", "beta"], total: 5 },
    items: [
      { type: "row", key: "a", title: "Updated", action: { id: "open", values: { ok: "yes", malformed: 5 } } },
      { type: "text", text: "No key" }, { type: "future", key: "b" },
    ],
  });
  const result = await actUI("sample", "details", "show");
  expect(result.lines).toEqual({ path: "test.txt", side: "new", start: 4, lines: ["alpha", "beta"], total: 5 });
  expect(outcome(result)).toMatchObject({
    reload: false, push: { state: '{"page":2}' },
    items: [{ type: "row", key: "a", title: "Updated", action: { id: "open", values: { ok: "yes" } } }],
  });
  expect(outcome(result)).not.toHaveProperty("pop");
});

it("decodes legacy empty buttons and review actions independently of malformed siblings", () => {
  const view = readView({ sections: [{
    items: [
      { type: "empty", title: "Nothing yet", action: { title: "Add", action: { id: "add" } } },
      { type: "diff", path: "README.md", threads: [
        { line: 4, side: "old", comments: [null, { author: "Reviewer", body: "A comment" }], reply: { id: "reply" }, resolve: { id: false } },
        { line: "3", comments: [] },
      ] },
    ],
  }] });
  const [empty, diff] = view.sections[0].items;
  expect(empty.button).toEqual({ title: "Add", action: { id: "add" } });
  expect(empty.action).toBeUndefined();
  expect(diff.threads).toEqual([
    { line: 4, side: "old", comments: [{ author: "Reviewer", body: "A comment" }], reply: { id: "reply" }, resolve: undefined },
  ]);
});

it("keeps the table cell and chart tone behavior for values outside the current render vocabulary", () => {
  const view = readView({ sections: [{ items: [{
    type: "table", columns: [{ title: "A" }, { title: "B" }], rows: [[0, false, "extra"], [null]],
  }, {
    type: "chart", kind: "line", series: [
      { tone: "future", points: [{ label: "Monday", value: 0 }] },
      { color: "future", points: [{ label: "Monday", value: 1 }] },
    ],
  }] }] });
  const [table, chart] = view.sections[0].items;
  expect(tableRows(table)).toEqual([["0", "false"], ["", ""]]);
  expect(seriesColors(chart.series ?? [])).toEqual(["var(--ink-3)", "var(--series-1)"]);
});

it("decodes nested tile fields and retains valid gauges, images and switch values", () => {
  const view = readView({ sections: [{ items: [{
    type: "grid",
    tiles: [
      null,
      { title: "Status", active: false, subtitle: { bad: true },
        image: { url: "https://example.com/status.png", width: 48, height: "wrong" },
        control: { kind: "switch", name: "status", on: false, action: { id: "toggle" } },
        gauge: { ratio: 0, unit: "GB", color: "future" },
      },
    ],
  }] }] });
  expect(view.sections[0].items[0].tiles).toEqual([{
    title: "Status", active: false, image: { url: "https://example.com/status.png", width: 48 },
    control: { kind: "switch", name: "status", on: false, action: { id: "toggle" } },
    gauge: { ratio: 0, unit: "GB", color: "future" },
  }]);
});

it("skips unknown components and allows HTML only when the assistant card requests it", () => {
  const raw = {
    sections: [
      { items: [{ type: "html", key: "card", html: "<p>Example</p>", height: 60 }] },
      { items: [{ type: "future", key: "new" }], more: { action: { id: "more" } } },
    ],
  };
  expect(readView(raw).sections).toEqual([{ items: [], more: { action: { id: "more" } } }]);
  expect(readView(raw, { html: true }).sections[0].items).toEqual([
    { type: "html", key: "card", html: "<p>Example</p>", height: 60 },
  ]);
});
