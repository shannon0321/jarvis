import type { IconName } from "../ui/icons";

/** What a computer is drawn as: a server where Linux runs, a Mac as what its system or its owner calls it, else a screen on a desk. */
export function computerIcon({ os, model = "", name = "" }: { os?: string; model?: string; name?: string } = {}): IconName {
  const called = `${model} ${name}`;
  return os === "linux" ? "server" : /book/i.test(called) ? "laptop" : /\bmini|macmini|studio/i.test(called) ? "macMini" : "machine";
}
