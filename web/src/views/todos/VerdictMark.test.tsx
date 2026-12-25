import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { VerdictMark } from "./VerdictMark";

it.each([
  // it passed; when to look again is set; it did not pass: sent back, or closed without its result
  ["verified", "done", "text-green"],
  ["waiting", "alarm", "text-status-waiting"],
  ["rework", "refused", "text-red"],
  ["closed", "refused", "text-red"],
  // the owner's to answer, handed in, and what a supervisor does on the way
  ["asks_owner", "needs", ""],
  ["handed_in", "claimed", "text-ink-2"],
  ["steer", "send", "text-status-working"],
  ["escalated", "ask", "text-ink-2"],
  ["heartbeat", "eye", "text-ink-3"],
  // nobody has ruled on it: the empty ring stands for that alone
  ["none", "next", ""],
])("draws %s as %s", (kind, drawing, colour) => {
  const [, drawn, classes] = /<svg[^>]* data-(?:glyph|icon)="(\w+)"[^>]* class="([^"]*)"/.exec(renderToStaticMarkup(<VerdictMark kind={kind} />)) ?? [];
  expect([drawn, classes?.replace("state-glyph", "").trim()]).toEqual([drawing, colour]);
});
