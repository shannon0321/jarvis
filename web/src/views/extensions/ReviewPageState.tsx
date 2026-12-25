import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { changeId, LineCache, setViewedHere, viewedHere } from "../../lib/code-review";
import { storedValue, storeValue } from "../../lib/compatibility";
import { uiPrefChanged } from "../../lib/ui-prefs";
import type { UIItem, UIView } from "../../lib/extension-ui";
import { useNativeState, type NativeLocal } from "./native-state";
import { ReviewContext, type ReviewApi } from "./review-context";

const WS_KEY = "persona.diff.whitespace";

/** The diffs of a view by path, the files of its trees by path. */
function indexReviewFiles(view: UIView | null) {
  const diffs = new Map<string, UIItem>();
  const entries = new Map<string, boolean>();
  for (const s of view?.sections ?? [])
    for (const it of s.items) {
      if (it.type === "diff" && it.path) diffs.set(it.path, it);
      if (it.type === "file_tree") for (const e of it.entries ?? []) if (e.kind !== "dir") entries.set(e.path, !!e.viewed);
    }
  return { diffs, entries };
}

/** Whether a view is a page of diffs (the toolbar, the keys and the review bar are drawn for it). */
export const reviewing = (view: UIView | null | undefined) => !!view?.sections.some((s) => s.items.some((it) => it.type === "diff"));

/**
 * The review state of one page: viewed marks (the extension's own, changed at once and sent with mark_viewed; or kept
 * in this browser when it has none), whitespace, and the lines that came, per page.
 */
export function ReviewProvider({ view, page, fetch, children, local, nativeCaches }: { view: UIView | null; page: string; fetch: ReviewApi["fetch"]; children: ReactNode; local?: NativeLocal; nativeCaches?: Map<string, LineCache> }) {
  const [over, setOver] = useState<Map<string, boolean>>(() => new Map());
  const [nativeOver, setNativeOver] = useNativeState<Record<string, boolean>>(local, "viewed", {});
  const [here, setHere] = useState<Set<string>>(viewedHere);
  const [whitespace, setWs] = useNativeState(local, "whitespace", () => {
    try {
      return storedValue(WS_KEY) === "1";
    } catch {
      return false;
    }
  });
  const cache = useRef(new Map<string, LineCache>());
  // each mark_viewed sent gets a number; a path's latest one on this page is the only one whose failure takes it back
  const marking = useRef({ n: 0, latest: new Map<string, number>() });
  useEffect(() => {
    setOver(new Map());
    cache.current = new Map();
    marking.current.latest = new Map();
  }, [page]);
  const index = useMemo(() => indexReviewFiles(view), [view]);
  const fetchRef = useRef(fetch);
  fetchRef.current = fetch;
  const api = useMemo<ReviewApi>(() => {
    const localId = (d: UIItem) => changeId(d.path ?? "", d.revision, d.hunks);
    const viewed = (path: string) => {
      const d = index.diffs.get(path);
      const o = local && d ? nativeOver[localId(d)] : over.get(path);
      if (o !== undefined) return o;
      if (local && d) return !!d.viewed;
      if (d && !d.mark_viewed) return here.has(localId(d));
      return d ? !!d.viewed : !!index.entries.get(path);
    };
    return {
      fetch: (a, v) => fetchRef.current(a, v),
      viewed,
      setViewed: (path, v) => {
        const d = index.diffs.get(path);
        if (local && d) setNativeOver((m) => ({ ...m, [localId(d)]: v }));
        else setOver((m) => new Map(m).set(path, v));
        // Native mark_viewed dispatch belongs to the displayed diff's handler, never this provider's latest index.
        if (local) return;
        // rejected by the extension: the mark it had goes back, as on the native path (DiffView's setViewed), unless
        // it was changed again since or the page is another one (its marks start afresh)
        if (d?.mark_viewed) {
          const was = viewed(path); // this render's mark, from before the change
          const mine = ++marking.current.n;
          marking.current.latest.set(path, mine);
          void fetchRef.current(d.mark_viewed, { path, viewed: String(v) }).then((r) => {
            if (!r && marking.current.latest.get(path) === mine) setOver((m) => new Map(m).set(path, was));
          });
        } else if (d) {
          setViewedHere(localId(d), v);
          setHere(viewedHere());
        }
      },
      whitespace,
      setWhitespace: (on) => {
        setWs(on);
        try {
          storeValue(WS_KEY, on ? "1" : "0");
          uiPrefChanged();
        } catch {
          // private mode
        }
      },
      lines: (path) => {
        const d = index.diffs.get(path);
        const key = nativeCaches && d ? localId(d) : path;
        const caches = nativeCaches ?? cache.current;
        const existing = caches.get(key);
        if (existing) return existing;
        const created = new LineCache();
        caches.set(key, created);
        return created;
      },
      drafts: view?.review?.count ?? 0,
    };
  }, [over, here, index, whitespace, view?.review?.count, local, nativeOver, nativeCaches]);
  return <ReviewContext.Provider value={api}>{children}</ReviewContext.Provider>;
}
