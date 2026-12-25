// Working is one blue (AGENTS/design/DESIGN_SYSTEM.md): the terracotta is the brand's, and warm colours ask for the owner.
import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { LiveThinking } from "./ThinkingCard";
import { TaskCard } from "./TaskCard";
import { LiveWorkLine } from "./WorkGroup";

it.each([
  ["the live line", <LiveWorkLine />],
  ["the live line that opens something", <LiveWorkLine words="Running tests" onOpen={() => {}} />],
  ["thinking", <LiveThinking />],
  ["a subagent's card", <TaskCard icon="agent" title="Review" status="running" meta={[]} onClick={() => {}} ariaLabel="Review" />],
])("%s spins in the working blue", (_, line) => {
  const html = renderToStaticMarkup(line);
  const spinner = /<span[^>]*data-spinner[^>]*>/.exec(html)![0];
  // inside a button a spinner takes the button's colour unless it names its own
  if (html.includes("<button")) expect(spinner).toMatch(/[" ]text-status-working[" ]/);
  else expect(spinner).toContain("text-status-working");
  expect(html).not.toContain("text-accent");
});
