import { parsePersonaEnvelope, stripLeadingContexts } from "./injected-envelope";

/** The same task boundaries and addresses drive report display, Agent attribution and work grouping.
 *  Envelopes own the links. Earlier messages name their tasks in numbered headings. */
export function supervisionSections(raw: string) {
  const rest = stripLeadingContexts(raw), text = rest.trim(), envelope = parsePersonaEnvelope(text);
  const meta = envelope?.meta;
  const body = (envelope?.body ?? rest).split(/^\s*How to handle (?:this signal|these signals):/m, 1)[0];
  const headings = [...body.matchAll(/^\d+\. (?:Task|Worker to-do) “(.+?)” \(([^,\n)]+), signals?=([^)\n]+)\)(?::\s*([^\n]+))?/gm)];
  const sections = headings.slice(0, 32).map((entry, index) => ({
    todo: meta?.todo_ids?.includes(entry[2]) ? entry[2] : meta?.todo_ids?.[index] ?? entry[2],
    title: entry[1], signals: entry[3], reason: entry[4] ?? "",
    block: body.slice(entry.index! + entry[0].length, headings[index + 1]?.index),
  }));
  return { text, meta, sections };
}
