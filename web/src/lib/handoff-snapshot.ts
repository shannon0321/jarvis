import type { SessionHandoff } from "./continuity-wire";
import { withoutModelOnlyBlocks } from "./transcript-prose";

type Part = "brief" | "snapshot" | "rules" | "decisions" | "quotes" | "summary" | "choices" |
  "constraints" | "waiting" | "notes" | "tasks" | "agents" | "pending" | "followups" | "excerpts";

const headings = new Map<string, Part>([
  ["Active Tasks Summary", "summary"],
  ["User Decisions (Verbatim)", "choices"],
  ["Non-Negotiable Rules", "constraints"],
  ["Waiting For User", "waiting"],
  ["Notes", "notes"],
  ["Open / Pending Review / Waiting Tasks", "tasks"],
  ["Active Agent Sessions", "agents"],
  ["Pending External Decisions", "pending"],
  ["Active Followups", "followups"],
  ["Recent Plain-Text Excerpts (Binary/Image Payloads Stripped)", "excerpts"],
]);

/** What was handed over, for a reader: why, when, and the notes by section. The segments' ids, the counts and the address
 *  of the transcript are for us, and stay in the record. `automatic`: the Manager began it because the context was full
 *  (rollover/automatic.go). The share in that reason is no news: it comes at 100 %, and in older records it is one of the
 *  model's window. */
const automatic = (reason: string) => /^automatic rollover at \d+% /.test(reason);

export function handoffSnapshot(body: string, snapshot?: SessionHandoff) {
  if (snapshot) {
    return { at: snapshot.at, reason: snapshot.reason, automatic: automatic(snapshot.reason), groups: snapshot.sections.filter(({ key }) => key !== "pointer") };
  }
  const [first, ...lines] = withoutModelOnlyBlocks(body).replace(/<\/?persona-[^>]*>/g, "").split(/\r?\n/);
  const at = /\(([^()]+)\)\.$/.exec(first)?.[1];
  const parts = new Map<Part, string[]>();
  let current: Part = "brief";
  let reason = "";
  const append = (key: Part, line: string) => {
    if (!parts.has(key)) parts.set(key, []);
    parts.get(key)!.push(line);
  };
  for (const line of lines) {
    if (line === lines[0] && line.startsWith("Reason: ")) { reason = line.slice(8); continue; }
    if (line.startsWith("Read-only transcript pointer: ")) continue;
    if (line.startsWith("## Handoff Brief")) { current = "brief"; continue; }
    if (line.startsWith("## Live State Snapshot")) { current = "snapshot"; continue; }
    if (line.startsWith("Use these records to verify the brief.")) continue;
    const section = line.startsWith("### ") && headings.get(line.slice(4));
    if (section) { current = section; continue; }
    const record = /^\[(rule|owner decision|owner quote) \| ([^\]]*)\] (.*)$/.exec(line);
    if (record) {
      current = record[1] === "rule" ? "rules" : record[1] === "owner decision" ? "decisions" : "quotes";
      append(current, record[3] + " · " + record[2]);
    } else {
      append(current, line);
    }
  }
  const groups = Array.from(parts, ([key, content]) => ({ key, text: content.join("\n").trim() })).filter((part) => part.text);
  return { at, reason, automatic: automatic(reason), groups };
}
