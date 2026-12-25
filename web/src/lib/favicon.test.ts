// @vitest-environment jsdom
// The tab while something waits for the owner: the butler brings a letter, in his own files, and another look wears the badge.
import { afterEach, beforeEach, expect, it } from "vitest";
import { notificationIcon, setFaviconBadge, setFaviconBase } from "./favicon";

const LOOK = { light: "data:image/png;base64,TA==", dark: "data:image/png;base64,RA==" };
beforeEach(() => {
  document.head.innerHTML = ["tab-16.png|16x16|light", "tab-32.png|32x32|light", "tab-dark-16.png|16x16|dark", "tab-dark-32.png|32x32|dark"]
    .map((link) => link.split("|")).map(([href, sizes, scheme]) => `<link rel="icon" href="${href}" sizes="${sizes}" media="(prefers-color-scheme: ${scheme})">`).join("");
});
afterEach(() => {
  setFaviconBadge("");
  setFaviconBase(null);
});
const icons = () => [...document.querySelectorAll('link[rel="icon"]')].map((link) => link.getAttribute("href"));
const HIS = ["tab-16.png", "tab-32.png", "tab-dark-16.png", "tab-dark-32.png"];

it("shows the butler with a letter while something waits, in every size and scheme, and without it again", () => {
  setFaviconBadge("3");
  expect(icons()).toEqual(["tab-letter-16.png", "tab-letter-32.png", "tab-letter-dark-16.png", "tab-letter-dark-32.png"]);
  setFaviconBadge("12");
  expect(icons()[0]).toBe("tab-letter-16.png");
  setFaviconBadge("");
  expect(icons()).toEqual(HIS);
});

it("leaves the letter to him: another look keeps its picture, under a drawn badge", async () => {
  setFaviconBadge("1");
  setFaviconBase(LOOK);
  await Promise.resolve();
  expect(icons().some((href) => href!.includes("letter"))).toBe(false);
  setFaviconBadge("");
  expect(icons()).toEqual([LOOK.light, LOOK.light, LOOK.dark, LOOK.dark]);
  expect(notificationIcon()).toBe(LOOK.light);
  setFaviconBase(null);
  expect(icons()).toEqual(HIS);
  expect(notificationIcon()).toBe("/app-icon-192.png");
});
