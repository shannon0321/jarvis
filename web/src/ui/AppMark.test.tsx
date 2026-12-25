// @vitest-environment jsdom
// The mark: the butler is drawn by the page, small as his head and large as the app icon, and fetches nothing. Another look shows one
// picture, the page theme's, so the browser fetches one file.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it } from "vitest";
import { MOCHI_ICON, setLookIcon } from "../lib/look-icon";
import { MOCHI_PERSONA } from "../lib/persona";
import { AppMark } from "./AppMark";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
let host: HTMLDivElement;
let root: Root;
beforeEach(() => {
  host = document.createElement("div");
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  setLookIcon(null);
  document.documentElement.classList.remove("dark");
});
const drawn = () => host.querySelector("svg")?.getAttribute("viewBox");

it("draws the butler: his head where it is small, the app icon where it is large", () => {
  act(() => root.render(<AppMark size={32} />));
  expect(drawn()).toBe("0 0 16 16");
  act(() => root.render(<AppMark size={96} />));
  expect(drawn()).toBe("0 0 24 24");
  expect(host.querySelector(".butler-ground")).not.toBeNull();
  expect(host.querySelector("img")).toBeNull();
});

it("shows another look's one picture for the page's theme, and swaps it with the theme", async () => {
  act(() => root.render(<AppMark size={32} />));
  act(() => setLookIcon(MOCHI_PERSONA));
  const pictures = () => [...host.querySelectorAll("img")].map((i) => i.getAttribute("src"));
  expect(pictures()).toEqual([MOCHI_ICON.light]);
  document.documentElement.classList.add("dark");
  await act(async () => {}); // the class observer's callback
  expect(pictures()).toEqual([MOCHI_ICON.dark]);
  act(() => setLookIcon(null));
  expect(pictures()).toEqual([]);
  expect(drawn()).toBe("0 0 16 16");
});
