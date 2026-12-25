import { bench } from "vitest";
import type { Item } from "./types";
import { mergeItems } from "./transcript-items";

const assistant = (seq: number): Item => ({ id: `a${seq}#0`, seq, role: "assistant", kind: "text", text: "Answer" });
const have: Item[] = [];
for (let n = 0; n < 500; n++) {
  const first = n * 23 + 1;
  have.push({
    id: `fold:t${first}#0`, seq: first, role: "assistant", kind: "fold",
    fold: { items: 4, tools: 2, thoughts: 0, through_seq: first + 3, through_id: `t${first + 3}#0` },
  });
  for (let seq = first + 4; seq < first + 23; seq++) have.push(assistant(seq));
}
const normalized = mergeItems([], have);
const append = [assistant(11_501)];
const lastFold = 499 * 23 + 1;
const overlap: Item[] = [{ id: `t${lastFold + 1}#0`, seq: lastFold + 1, role: "assistant", kind: "tool_use" }];
const options = { iterations: 200, warmupIterations: 50 };

bench("append one item to 10,000 rows including 500 disjoint folds", () => {
  mergeItems(normalized, append);
}, options);

bench("append one item to the same rows without prior normalization", () => {
  mergeItems(have, append);
}, options);

bench("merge one item overlapping the last of 500 disjoint folds", () => {
  mergeItems(normalized, overlap);
}, options);
