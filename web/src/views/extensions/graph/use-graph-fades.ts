import { useLayoutEffect, useMemo, useRef } from "react";
import type { GraphRow } from "./graph-projection";

function signature({ node: n, parentTitle }: GraphRow): string {
  return JSON.stringify([
    n.title, n.badge?.text ?? "", n.subtitle ?? "", n.progress ?? null, n.tone ?? "", n.color ?? "",
    n.icon ?? "", n.group ?? "", n.action?.id ?? "", n.started_at ?? null, n.ended_at ?? null,
    n.detail ?? "", n.facts?.length ?? 0, n.links?.map((l) => `${l.title}\u0000${l.url}`) ?? [], parentTitle ?? "",
  ]);
}

export function useGraphFades(rows: GraphRow[]) {
  const committed = useRef(new Map<string, string>());
  const next = useMemo(() => new Map(rows.map((row) => [row.node.id, signature(row)])), [rows]);
  // The canvas owns the last committed drawing across stage replacement and discarded renders.
  useLayoutEffect(() => {
    committed.current = next;
  }, [next]);
  return (id: string) => committed.current.get(id) !== next.get(id);
}
