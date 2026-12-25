import { expect, it } from "vitest";
import { computerIcon } from "./computer-icon";

it("draws a computer as what it is", () => {
  expect(computerIcon({ os: "linux", name: "macbook-like" })).toBe("server");
  expect(computerIcon({ os: "darwin", model: "MacBook Pro" })).toBe("laptop");
  expect(computerIcon({ os: "darwin", name: "work-macbook" })).toBe("laptop");
  expect([computerIcon({ os: "darwin", model: "Mac mini" }), computerIcon({ os: "darwin", model: "Mac Studio" }), computerIcon({ os: "darwin", name: "mac-mini" }), computerIcon({ os: "darwin", model: "Macmini9,1" })]).toEqual(Array(4).fill("macMini"));
  // no mini in a word that only ends like one, and a screen where nobody knows more
  expect([computerIcon({ os: "darwin", name: "gemini" }), computerIcon({ os: "windows" }), computerIcon({ model: "iMac" }), computerIcon()]).toEqual(Array(4).fill("machine"));
});
