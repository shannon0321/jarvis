// @vitest-environment jsdom
import { act } from "react";
import { createRoot } from "react-dom/client";
import { describe, expect, it } from "vitest";
import { FACE_PERSONAS } from "../lib/persona";
import { drawingOf, FACES } from "./assistant-faces";
import { initials, PersonAvatar } from "./Faces";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
const faces = ["persona", ...FACE_PERSONAS] as const;

describe("the eight faces", () => {
  it("are the butler and the seven, each of sixteen pixels a side in colours it has", () => {
    expect(Object.keys(FACES)).toEqual(faces);
    for (const id of faces) {
      const { drawing, ink } = FACES[id];
      expect(drawing, id).toHaveLength(16);
      for (const row of drawing) expect(row, id).toHaveLength(16);
      for (const letter of new Set(drawing.join(""))) if (letter !== ".") expect(ink[letter], `${id} ${letter}`).toBeTruthy();
    }
  });

  it("shut their eyes: no eye is left, and the rest of the face stays", () => {
    for (const id of faces) {
      const open = drawingOf(id), shutEyes = drawingOf(id, true);
      expect(shutEyes, id).not.toEqual(open);
      expect(shutEyes.join(""), id).not.toContain("d");
      // only the rows that had eyes change
      expect(shutEyes.filter((row, y) => row !== open[y]).every((_, i) => i < 3), id).toBe(true);
      expect(open.filter((row, y) => !row.includes("d") && shutEyes[y] !== row), id).toEqual([]);
      expect(drawingOf(id, true), id).toBe(shutEyes);
    }
  });
});

describe("a person", () => {
  it("is two letters: the first of two words, of the one word, and a Chinese name's last two characters", () => {
    expect(["Alice", "Alice Bob", "alice", "王小明", "张伟", "A", "  ", "🙂🙂🙂"].map(initials)).toEqual(["Al", "AB", "al", "小明", "张伟", "A", "", "🙂🙂"]);
  });

  it("is one letter in a circle too small for two", async () => {
    const host = document.createElement("div"), root = createRoot(host);
    await act(async () => root.render(<><PersonAvatar name="Alice Bob" hue="teal" size={18} /><PersonAvatar name="王小明" hue="teal" size={16} /></>));
    expect([...host.querySelectorAll("[data-person]")].map((one) => one.textContent)).toEqual(["A", "明"]);
    act(() => root.unmount());
  });

  it("is a photo once there is one, and letters on their colour before", async () => {
    const host = document.createElement("div"), root = createRoot(host);
    await act(async () => root.render(<PersonAvatar name="Alice" hue="teal" size={64} />));
    expect([host.textContent, host.querySelector("span")!.getAttribute("style")]).toEqual(["Al", expect.stringContaining("--who: var(--hue-teal)")]);
    await act(async () => root.render(<PersonAvatar name="Alice" photo="data:image/jpeg;base64,AA" hue="teal" size={64} />));
    expect(host.querySelector("img")!.getAttribute("src")).toBe("data:image/jpeg;base64,AA");
    act(() => root.unmount());
  });
});
