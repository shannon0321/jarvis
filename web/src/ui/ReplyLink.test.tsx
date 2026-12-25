// @vitest-environment jsdom
// A link to an Agent's own words, as a reply of Main's draws it.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it } from "vitest";
import { underEntry } from "../lib/entry";
import { getState, reset, upsertSession } from "../lib/store";
import type { Todo } from "../lib/todos";
import type { Session } from "../lib/types";
import { Markdown } from "./Markdown";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const TO = "/s/box/agent-1?at=msg-9%230";
let host: HTMLDivElement;
let root: Root;

beforeEach(() => {
  history.replaceState(null, "", "/");
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  reset();
});

/** The links to an Agent's message in `text`, each by how it is drawn and what it says. */
function drawn(text: string, props: { mid?: string; streaming?: boolean } = { mid: "box" }) {
  act(() => root.render(<Markdown text={text} lineBreaks {...props} />));
  return links().map((a) => [a.dataset.replyLink, a.textContent]);
}
const links = () => [...host.querySelectorAll<HTMLAnchorElement>("[data-reply-link]")];
const agent = (patch: Partial<Session> = {}) => act(() => upsertSession({ machine_id: "box", session_id: "agent-1", title: "Rewrite the export", state: "idle", status: "idle", ...patch } as Session));

it("is a card on a line of its own, and words in ink among others", () => {
  expect(drawn(`Go with option B.\n\n[The full assessment](${TO})`)).toEqual([["card", "The full assessment"]]);
  expect(drawn(`Go with option B:\n**[The full assessment](${TO})**`)).toEqual([["card", "The full assessment"]]);
  expect(drawn(`Go with B, see [the assessment](${TO}).`)).toEqual([["words", "the assessment"]]);
  expect(drawn(`- [One](${TO})\n- [Two](${TO}): not yet\n\n> [Quoted](${TO})\n\n| a |\n| --- |\n| [Cell](${TO}) |`).map(([look]) => look)).toEqual(["words", "words", "words", "words"]);
});

it("never shows an address: one written bare is called what the Agent is", () => {
  expect(drawn(`Done.\n\n${TO}`)).toEqual([["card", "Agent 的回复"]]);
  agent();
  expect(links().map((a) => a.textContent)).toEqual(["Rewrite the export"]);
  for (const text of [`见 ${TO}。`, `see (${TO})`, `[${TO}](${TO})`, `[agent-1](${TO})`, `[msg-9#0](${TO})`]) {
    expect(drawn(text).map(([, words]) => words), text).toEqual(["Rewrite the export"]);
    expect(host.textContent, text).not.toContain("agent-1");
  }
  // archived, it is no longer among the sessions, and its task still has its title
  act(() => reset());
  act(() => { Object.assign(getState(), { todos: [{ id: "t1", title: "Task", created_at: "", updated_at: "", agents: [{ machine_id: "box", session_id: "agent-1", title: "Archived worker", linked_at: "" }] } as Todo] }); });
  expect(drawn(`见 ${TO}`)).toEqual([["words", "Archived worker"]]);
});

it("goes to that message in this page, from an old full address too, and the page it opens leads back", () => {
  agent();
  const full = `${location.origin}${TO}`;
  expect(drawn(`[a](${TO})\n\n[b](${full})`).length).toBe(2);
  expect(links().map((a) => a.getAttribute("href"))).toEqual([TO, TO]);
  expect(links()[0]!.title).toContain("Rewrite the export");
  for (const a of links()) {
    history.replaceState(null, "", "/");
    act(() => a.dispatchEvent(new MouseEvent("click", { bubbles: true, cancelable: true })));
    expect(location.pathname + location.search).toBe(TO);
    expect(underEntry()?.path).toBe("/");
  }
});

it("leaves every other link as it was: an Agent's page, another site, a file on the computer", () => {
  expect(drawn("[page](/s/box/agent-1) [site](https://example.com/s/box/agent-1?at=x) [file](/s/src/main.ts) `/s/box/agent-1?at=x`")).toEqual([]);
  expect([...host.querySelectorAll("a")].map((a) => a.textContent)).toEqual(["page", "site", "file"]);
});

it("gives no link among words a look of its own, wherever it leads", () => {
  drawn(`[Agent](/s/box/agent-1) [words](${TO}) [task](/todos/t1) [talk](/persona/c1) [site](https://example.com) [file](/srv/app/main.ts)`);
  expect([...host.querySelectorAll("a")].map((a) => a.className)).toEqual(Array(6).fill(""));
});

it("reads as its words while it is still being written", () => {
  expect(drawn("See [the assessment](/s/box/agent-1?a", { mid: "box", streaming: true })).toEqual([]);
  expect(host.textContent).toBe("See the assessment");
});
