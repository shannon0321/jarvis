// The model and its thinking effort in English (#5032): Cindy's compact effort labels where there is little room. Persona's English
// "Very high" is "Extra" there and "Max" stays; the tooltip and the effort's own title keep the full name. The catalog is English
// before the modules load, as on an English page (some effort names are read once, at load).
import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { initI18n } from "../../i18n";

await initI18n("en");
const { pillEffort } = await import("../../lib/model-words");
const { ModelPill } = await import("./ModelPill");

it("says Extra for Very high and Max as it is, in the row only", () => {
  expect(pillEffort("xhigh")).toBe("Extra");
  expect(pillEffort("max")).toBe("Max");
  expect(pillEffort("high")).toBe("High");
  const html = renderToStaticMarkup(<ModelPill current={{ engine: "claude", provider: "gateway", model: "Opus 5.5", effort: "xhigh" }} onModel={() => {}} onLevel={() => {}} />);
  expect(html).toContain(">Extra</span>");
  expect(html).toContain('title="Claude Code · Opus 5.5 · gateway · Very high"');
  expect(html).toContain('aria-label="Select model. Current: Opus 5.5"');
  expect(html).toContain('aria-label="Select thinking effort. Current: Very high" title="Thinking effort · Very high"');
});
