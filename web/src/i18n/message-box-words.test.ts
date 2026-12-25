import { expect, it } from "vitest";
import en from "./locales/en/chat-chatview.json";
import zh from "./locales/zh-Hans/chat-chatview.json";

/** A Latin character is about half as wide as a Chinese one. */
const width = (text: string) => [...text].reduce((sum, c) => sum + (c.charCodeAt(0) > 0x2e80 ? 2 : 1), 0);

it.each([["en", en], ["zh-Hans", zh]] as const)("what the message box says is read whole on a phone 360 px wide (%s)", (_, words) => {
  const said = Object.entries(words).filter(([key]) => key.endsWith("_placeholder")).map(([, text]) => text.replace("{device}", "MacBook Pro"));
  expect(said.length).toBeGreaterThan(8);
  expect(said.filter((text) => width(text) > 26)).toEqual([]); // the box leaves them 218 px of 16 px type
});
