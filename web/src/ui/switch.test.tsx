import { describe, expect, it } from "vitest";
import { renderToStaticMarkup } from "react-dom/server";
import { Switch } from "./atoms";
import { Switch as AssistantSwitch } from "../views/assistant/parts";

describe("Switch (#3675)", () => {
  it("draws the knob with the knob shadow, never the button's ring", () => {
    for (const on of [true, false]) {
      const html = renderToStaticMarkup(<Switch on={on} label="x" onChange={() => {}} />);
      expect(html).toContain("shadow-knob");
      expect(html).not.toContain("shadow-btn");
      expect(html).toContain(on ? "bg-switch-on" : "bg-switch-off");
      expect(html).toMatch(/class="switch /);
    }
  });

  it("is the same component on the assistant pages", () => {
    const a = renderToStaticMarkup(<AssistantSwitch checked label="x" onChange={() => {}} />);
    const b = renderToStaticMarkup(<Switch on label="x" title="x" onChange={() => {}} />);
    expect(a).toContain(b);
  });

  it("rounds its keyboard focus ring to the pill", () => {
    expect(renderToStaticMarkup(<Switch on label="x" title="x" onChange={() => {}} />)).toMatch(/class="switch [^"]*\brounded-full\b/);
  });
});
