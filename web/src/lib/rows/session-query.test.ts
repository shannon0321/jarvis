import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";
import { newerFirst, rowTime, compareListIds, sessionTuple } from "../session-identity";
import { sessionCounts, sessionQuery, type SessionFacts } from "./session-query";

interface FixtureRow { machine_id: string; session_id: string; updated_at: string; f: SessionFacts }
interface FixtureQuery { query: string; rows: string[]; counts: Record<string, unknown> }
const fixture = JSON.parse(readFileSync(new URL("../../../../spec/fixtures/session-rows/queries.json", import.meta.url), "utf8")) as { rows: FixtureRow[]; queries: FixtureQuery[] };

const listed = fixture.rows.map((row) => ({ id: sessionTuple(row.machine_id, row.session_id), machine: row.machine_id, f: row.f, at: rowTime(row.updated_at) }))
  .sort((a, b) => newerFirst(a.at, b.at) || compareListIds(a.id, b.id));

describe("a sessions query over the pushed rows", () => {
  it.each(fixture.queries.filter(({ query }) => query !== "include_hidden=1").map((q) => [q.query || "(everything)", q] as const))("answers %s as the hub's index does", (_, { query, rows, counts }) => {
    const parsed = sessionQuery(new URLSearchParams(query))!;
    const taken = listed.filter(parsed.matches);
    expect(taken.map(({ id }) => id)).toEqual(rows);
    const folded = parsed.foldedSupervisor ? listed.filter(parsed.foldedSupervisor).length : 0;
    const { revision, ...said } = sessionCounts(taken, parsed, folded, "r");
    expect(revision).toBe("r");
    expect(said).toEqual(counts);
  });

  it("leaves words, hidden folders, a directory and pages to the hub, whatever shape the answer is asked in", () => {
    for (const query of ["q=x", "search=x", "include_hidden=1", "directory=%2Fsrv&machine_id=m1", "session_id=s", "cursor=c", "since=r", "catalog=1"]) {
      expect(sessionQuery(new URLSearchParams(query)), query).toBeUndefined();
    }
    const key = (query: string) => sessionQuery(new URLSearchParams(query))!.key;
    expect(key("roots=1&state=idle&summary=1&limit=50")).toBe(key("counts=1&state=idle&roots=1&with_counts=1"));
    expect(key("state=idle")).not.toBe(key("state=working"));
  });
});
