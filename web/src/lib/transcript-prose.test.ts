import { expect, it } from "vitest";
import { transcriptProse } from "./transcript-prose";

it("hides decorated silence markers without stripping the edges of ordinary replies", () => {
  for (const text of [" “*SILENT*”！ ", '"[NO_UPDATES]".', " `NO_ACTION` ", "[nothing_to_report]"]) {
    expect(transcriptProse(text)).toBe("");
  }
  const reply = "  **A normal reply**。  ";
  expect(transcriptProse(reply)).toBe(reply);
  expect(transcriptProse("Visible text\n[ it says merged ]")).toBe("Visible text\n[ it says merged ]");
  expect(transcriptProse("Visible text\n[it says not deployed] \n")).toBe("Visible text");
  expect(transcriptProse("Visible text\n<persona-context>hidden")).toBe("Visible text");
  expect(transcriptProse('<persona-envelope>{"v":1,"channel":"supervision","kind":"supervise"}</persona-envelope>\nVisible text').trim()).toBe("Visible text");
  expect(transcriptProse('Visible text\n<persona-envelope>{"v":1,"clipped":true')).toBe("Visible text");
});
