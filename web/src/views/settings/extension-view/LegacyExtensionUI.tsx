import { useCallback, useEffect, useRef, useState, type ReactNode } from "react";
import { t } from "../../../i18n";
import { ApiError, errorText } from "../../../lib/api";
import { keepLoaded, patchView } from "../../../lib/code-review";
import { wideView } from "../../../lib/code-view";
import { pushInner } from "../../../lib/entry";
import {
  actUI, fieldValues, isUnsupported, numberProblem, outcome, pushPage, refreshDelay, renderUI, submitValues, UI_VERSION,
  type UIAction, type UIContext, type UIItem, type UIMore, type UIPage, type UIPush, type UIView,
} from "../../../lib/extension-ui";
import type { UIRowControl } from "../../../lib/extension-ui-v6";
import { openLink } from "../../../lib/links";
import { useLinkManager } from "../../../lib/manager-choice";
import { navigate } from "../../../lib/router";
import { Button, cx, Dialog, Loading, Spinner, toast } from "../../../ui/atoms";
import { Icon } from "../../../ui/icons";
import { KeysHelp, ReviewBar, ReviewKeys, ReviewProvider, ReviewToolbar, reviewing } from "../../extensions/DiffReview";
import { ViewSections } from "../../extensions/ViewBody";
import { SearchFilterBar, Tabs } from "./ExtensionSearchTabs";
import { useInvalidate, useRefresh } from "./useExtensionRefresh";

/** An object without one key (the same object when it does not have it). */
function without<T>(o: Record<string, T>, k: string): Record<string, T> {
  if (!(k in o)) return o;
  const { [k]: _gone, ...rest } = o;
  return rest;
}

/** The controls' values to keep showing when the view is drawn: those whose request is still on its way. */
function keepFlying(c: Record<string, string>, flying: Map<string, unknown>): Record<string, string> {
  const keys = Object.keys(c);
  if (keys.every((k) => flying.has(k))) return c;
  return Object.fromEntries(keys.filter((k) => flying.has(k)).map((k) => [k, c[k]]));
}

/** Where a pushed page opens when the view cannot hold a stack (a card, a section on another page): the full page. */
export function pageHref(extension: string, ui: string, state?: string): string {
  return `/extension/${encodeURIComponent(extension)}/${encodeURIComponent(ui)}${state ? `?state=${encodeURIComponent(state)}` : ""}`;
}

export function LegacyExtensionUI({
  extension, ui, context, embedded, compact, bare, title, onUnsupported, onMissing, onFailed, revision, onOpenSource, pages, history: withHistory, state: firstState, onWide, onDepth, navigation, active = true, manager,
  placeholder, onView,
}: {
  extension: string; ui: string; context?: UIContext; embedded?: boolean; compact?: boolean; bare?: boolean; title?: string;
  /** Whose extension it is (another manager's inbox item or computer); none: the default's. */
  manager?: string;
  onUnsupported?: () => void; onMissing?: () => void; onFailed?: (e: unknown) => void; revision?: string; onOpenSource?: () => void;
  pages?: "stack" | "open"; history?: boolean; state?: string;
  /** A native/legacy mixed stack has one history owner; HTTP entries delegate navigation. */
  navigation?: { push: (page: UIPush) => void; pop: () => void };
  active?: boolean;
  /** The view drawn needs a wide page (UI version 4: split, code, diffs) or not. */
  onWide?: (wide: boolean) => void;
  /** How many pages deep its stack is, whenever that changes (Inbox Sources keeps its List / Relationships switch on the first). */
  onDepth?: (depth: number) => void;
  /** Drawn instead of the loading state until the first view is (the page's last view, ExtensionUI's `remember`). */
  placeholder?: ReactNode;
  /** The first page drew a view not typed into, asked with UI `version` (by `manager`'s extension; none: the default's). */
  onView?: (view: UIView, version: number, manager?: string) => void;
}) {
  const [stack, setStack] = useState<UIPage[]>(() => [{ ui, ...(firstState ? { state: firstState } : {}) }]);
  const linkManager = useLinkManager();
  const top = stack[stack.length - 1];
  const [view, setView] = useState<UIView | null>(null);
  const [error, setError] = useState("");
  const [unsupported, setUnsupported] = useState(false);
  const [loading, setLoading] = useState(false);
  const [values, setValues] = useState<Record<string, string>>({});
  const [busy, setBusy] = useState("");
  // `done`: told whether the action asked about was done (a code component's act waits for it)
  const [confirming, setConfirming] = useState<{ action: UIAction; destructive: boolean; values?: Record<string, string>; control?: { c: UIRowControl; value: string }; done?: (ok: boolean) => void } | null>(null);
  // UI version 6: a control's value the user chose, by its name, shown until the extension's answer is drawn; the ones on
  // their way more than a second (a small spinner); each control's request on its way and the latest change made meanwhile
  const [controls, setControls] = useState<Record<string, string>>({});
  const [slow, setSlow] = useState<Record<string, boolean>>({});
  const flight = useRef(new Map<string, { timer: ReturnType<typeof setTimeout>; queued?: { c: UIRowControl; value: string } }>());
  const [drawnAt, setDrawnAt] = useState(0);
  const [query, setQuery] = useState(""); // the search box as typed
  const stateRef = useRef<string | undefined>(top.state);
  const drawnRef = useRef(false); // a view has been drawn
  const ctxKey = `${context?.launcher ?? ""}\n${context?.machine ?? ""}\n${context?.item ?? ""}\n${context?.size ?? ""}`;
  const mode = pages ?? (compact || embedded ? "open" : "stack");
  const depth = stack.length;
  const pageKey = `${depth}\n${top.ui}`;
  useEffect(() => onDepth?.(depth), [depth, onDepth]);

  // the first page follows the props (a different extension or page opened in the same place)
  useEffect(() => {
    setStack([{ ui, ...(firstState ? { state: firstState } : {}) }]);
  }, [extension, ui, firstState]);

  // keep: drawn again for the same thing, the fields typed into stay as typed
  const show = (v: UIView, keep = false) => {
    // drawn again for the same page: the diffs loaded since stay (UI version 5)
    setView((before) => (keep ? keepLoaded(before, v) : v));
    const start = fieldValues(v);
    setValues((old) => (keep ? Object.fromEntries(Object.entries(start).map(([k, x]) => [k, old[k] ?? x])) : start));
    stateRef.current = v.state;
    drawnRef.current = true;
    // a control's choice stays only while its request is on its way: once answered, what the extension draws is shown
    setControls((c) => keepFlying(c, flight.current));
    if (!keep) setQuery(v.search?.value ?? "");
    setError("");
    setUnsupported(false); // a view drawn is something here
    setDrawnAt(Date.now());
  };
  // Every request that draws the whole view (a draw, a press, a search) takes the next number when it leaves: an answer
  // whose number is not the latest any more is older than what was asked since (a press, another page, the next search)
  // and is not drawn, nor its error shown (#4931).
  const asked = useRef(0);
  const inFlightRef = useRef(false);
  const load = useCallback((keep?: boolean) => {
    const mine = ++asked.current;
    inFlightRef.current = true;
    setLoading(true);
    renderUI(extension, top.ui, context, stateRef.current, manager)
      .then((v) => mine === asked.current && show(v, keep === true))
      .catch((e) => {
        if (mine !== asked.current) return;
        if (isUnsupported(e)) (setUnsupported(true), onUnsupported?.());
        else if (onMissing && e instanceof ApiError && e.status === 404 && depth === 1) onMissing();
        else if (onFailed && !drawnRef.current) onFailed(e);
        else {
          setError(errorText(e));
          setDrawnAt(Date.now()); // a failed refresh waits a whole interval too
        }
      })
      .finally(() => {
        if (mine === asked.current) inFlightRef.current = false;
        setLoading(false);
      });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [extension, pageKey, ctxKey, manager]);
  // a new page (pushed, popped, another one): its own state, a fresh view
  useEffect(() => {
    stateRef.current = top.state;
    drawnRef.current = false;
    setView(null);
    setError("");
    setUnsupported(false); // "nothing here" was the page before's answer
    load();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [load]);
  const wide = wideView(view);
  useEffect(() => {
    if (view) onWide?.(wide);
  }, [wide, view, onWide]);
  // the first page as the extension drew it, unless its fields hold what was typed and not sent (a redraw keeps them)
  const valuesNow = useRef(values);
  valuesNow.current = values;
  useEffect(() => {
    const start = fieldValues(view);
    if (view && depth === 1 && Object.entries(start).every(([k, v]) => (valuesNow.current[k] ?? v) === v)) onView?.(view, UI_VERSION, manager);
  }, [view, depth, onView, manager]);
  useRefresh(active ? refreshDelay(view) : 0, drawnAt, () => {
    if (!busy) load(true);
  });
  useInvalidate(
    extension,
    top.ui,
    () => {
      if (active && !busy) load(true);
    },
    // Skip the initial non-resumed hello while the first draw started before hello is already in flight.
    () => !drawnRef.current && inFlightRef.current,
  );
  const drawnFor = useRef(revision);
  useEffect(() => {
    if (drawnFor.current === revision) return;
    drawnFor.current = revision;
    if (drawnRef.current) load(true);
  }, [revision, load]);

  // the browser's back pops a page pushed here (a full page only: a section or a card never holds one)
  const historied = !navigation && (withHistory ?? (!embedded && !compact && mode === "stack"));
  useEffect(() => {
    if (!historied) return;
    const onPop = (e: PopStateEvent) => {
      const at = typeof (e.state as { extPage?: unknown } | null)?.extPage === "number" ? (e.state as { extPage: number }).extPage : 1;
      setStack((s) => (at < s.length ? s.slice(0, Math.max(1, at)) : s));
    };
    addEventListener("popstate", onPop);
    return () => removeEventListener("popstate", onPop);
  }, [historied]);

  const push = (p: UIPush) => {
    if (navigation) { navigation.push(p); return; }
    if (mode === "open") {
      navigate(pageHref(extension, p.ui || top.ui, p.state));
      return;
    }
    const next = pushPage(stack, p, top.ui);
    if (historied && next.length > stack.length) pushInner({ extPage: next.length });
    setStack(next);
  };
  const pop = () => {
    if (navigation) { navigation.pop(); return; }
    if (stack.length <= 1) return;
    if (historied) history.back(); // the popstate above takes the page off
    else setStack((s) => s.slice(0, -1));
  };

  // resolves to whether the action was done: false when it did not go (a field not a number) or failed
  const run = async (action: UIAction, extra?: Record<string, string>): Promise<boolean> => {
    if (action.push) {
      push(action.push);
      return true;
    }
    // the fields' values (when it submits), what the component sends, then what the action carries (UI version 4)
    const merged = { ...(action.submit ? submitValues(view, values) : {}), ...extra, ...action.values };
    const sent = action.submit || extra || action.values ? merged : undefined;
    if (sent && view) {
      const bad = view.sections.flatMap((s) => s.items).find((it) => it.type === "field" && it.kind === "number" && it.name && numberProblem(sent[it.name] ?? ""));
      if (bad) {
        toast(t("settings-extensionview.not_a_number", { field: bad.label || bad.name || "" }), "error");
        return false;
      }
    }
    setBusy(action.id);
    const mine = ++asked.current;
    try {
      const r = outcome(await actUI(extension, top.ui, action.id, { context, state: stateRef.current, values: sent, manager }), context?.item);
      // what it says to do is still done; the view it answers only while nothing was asked since
      const latest = mine === asked.current;
      if (r.view && latest) show(r.view, !!(extra && "q" in extra)); // a search keeps what is typed
      if (r.items && latest) setView((v) => (v ? patchView(v, r.items) : v));
      if (r.toast) toast(r.toast, "ok");
      if (r.url) openLink(r.url, undefined, linkManager);
      if (r.source) onOpenSource?.();
      if (r.push) push(r.push);
      if (r.pop) pop();
      if (r.reload) load();
      return true;
    } catch (e) {
      // an older one's "unsupported" does not take away a view drawn since; a press that failed still says so
      if (isUnsupported(e)) {
        if (mine === asked.current) (setUnsupported(true), onUnsupported?.());
      } else toast(t("settings-extensionview.action_failed", { error: errorText(e) }), "error");
      return false;
    } finally {
      setBusy("");
    }
  };
  // an action that does not hold the page (UI version 5: a diff's lines, a viewed mark, a diff loaded as it comes near):
  // its components go in place, a new view is shown as a redraw; it says what was answered, null when it failed
  const fetchQuiet = useCallback(
    async (action: UIAction, extra?: Record<string, string>) => {
      // it does not take a number (it does not make a draw on its way older), but its view is not drawn over a newer one
      const at = asked.current;
      try {
        const r = await actUI(extension, top.ui, action.id, { context, state: stateRef.current, values: { ...extra, ...action.values }, manager });
        if (r.items?.length) setView((v) => (v ? patchView(v, r.items) : v));
        if (r.view && at === asked.current) show(r.view, true);
        if (r.toast) toast(r.toast, "ok");
        return r;
      } catch (e) {
        toast(t("settings-extensionview.action_failed", { error: errorText(e) }), "error");
        return null;
      }
    },
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [extension, pageKey, ctxKey, manager],
  );
  // UI version 6: a control changed (docs/extensions/extensions.md "UI version 6" "Controls"). The new value shows at once; one
  // request per control is on its way at a time, a change made meanwhile goes after it (the latest only). The answer's
  // view or items say what the control is now; an empty answer draws the page again; a failure puts the extension's
  // last value back and says why. A redraw meanwhile (invalidate, refresh) keeps the user's value until its own answer.
  const sendControl = async (c: UIRowControl, value: string) => {
    const entry: { timer: ReturnType<typeof setTimeout>; queued?: { c: UIRowControl; value: string } } = {
      timer: setTimeout(() => setSlow((x) => ({ ...x, [c.name]: true })), 1000),
    };
    flight.current.set(c.name, entry);
    const at = asked.current;
    let r: ReturnType<typeof outcome> | null = null;
    try {
      r = outcome(await actUI(extension, top.ui, c.action.id, { context, state: stateRef.current, values: { ...c.action.values, [c.name]: value }, manager }), context?.item);
    } catch (e) {
      toast(t("settings-extensionview.action_failed", { error: errorText(e) }), "error");
    }
    clearTimeout(entry.timer);
    setSlow((x) => without(x, c.name));
    flight.current.delete(c.name);
    // changed again while this one was on its way: the latest goes now, and stays shown
    if (entry.queued) void sendControl(entry.queued.c, entry.queued.value);
    else if (!r) setControls((x) => without(x, c.name)); // failed: the extension's last value again
    if (!r) return;
    if (r.view && at === asked.current) show(r.view, true);
    if (r.items) setView((v) => (v ? patchView(v, r.items) : v));
    if ((r.view || r.items) && !entry.queued) setControls((x) => without(x, c.name));
    if (r.toast) toast(r.toast, "ok");
    if (r.url) openLink(r.url, undefined, linkManager);
    if (r.push) push(r.push);
    if (r.pop) pop();
    if (r.reload) load(true);
  };
  const applyControl = (c: UIRowControl, value: string) => {
    setControls((x) => ({ ...x, [c.name]: value }));
    const on = flight.current.get(c.name);
    if (on) on.queued = { c, value };
    else void sendControl(c, value);
  };
  const changeControl = (c: UIRowControl, value: string) => {
    if (c.disabled) return;
    // asked first when the action says so; cancelled, nothing changed
    if (c.action.confirm?.trim()) setConfirming({ action: c.action, destructive: false, control: { c, value } });
    else applyControl(c, value);
  };
  useEffect(() => {
    const live = flight.current;
    return () => live.forEach((f) => clearTimeout(f.timer));
  }, []);
  // a hub picture that does not load may have outlived its token (15 minutes): the page is drawn again, which signs
  // anew; at most once a minute, so a picture that is gone for good does not keep drawing the page
  const imageRedraw = useRef(0);
  const imageFailed = () => {
    if (Date.now() - imageRedraw.current < 60_000 || busy) return;
    imageRedraw.current = Date.now();
    load(true);
  };
  const [keysOpen, setKeysOpen] = useState(false);
  const isReview = !compact && !embedded && reviewing(view);
  const press = (action: UIAction, destructive = false) => {
    if (busy) return;
    if (action.confirm?.trim()) setConfirming({ action, destructive });
    else void run(action);
  };
  // a code hosting component's action (UI version 4): with its own values (a path, a line, a comment), confirmed first
  // when it says so. It resolves to whether it was done (false: busy, cancelled at the confirmation or failed), so a
  // box clears what was typed only once the extension has taken it.
  const act = (action: UIAction, extra?: Record<string, string>): Promise<boolean> => {
    if (busy) return Promise.resolve(false);
    if (action.confirm?.trim()) return new Promise((done) => setConfirming({ action, destructive: false, values: extra, done }));
    return run(action, extra);
  };
  const cancelConfirm = () => {
    confirming?.done?.(false);
    setConfirming(null);
  };
  // a segmented acts as soon as another choice is made: its own value goes along (the rest only when it submits)
  const choose = (item: UIItem, value: string) => {
    if (busy || !item.name || !item.action) return;
    setValues((x) => ({ ...x, [item.name!]: value }));
    void run(item.action, { [item.name]: value });
  };
  // the search box, the filter and "Load more" send what the list is narrowed to: the text typed and the filter's choice
  const listValues = (): Record<string, string> => ({
    ...(view?.search ? { q: query } : {}),
    ...(view?.tabs ? { [view.tabs.name]: values[view.tabs.name] ?? view.tabs.value } : {}),
    ...(view?.filter ? { [view.filter.name]: values[view.filter.name] ?? view.filter.value ?? view.filter.choices[0]?.value ?? "" } : {}),
  });
  const more = useCallback((m: UIMore) => {
    if (!busy) void run(m.action, listValues());
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [busy, view, query, values]);
  // typed into the search box: asked 0.3 s after the last key
  const searched = useRef(query);
  useEffect(() => {
    const s = view?.search;
    if (!s || query === searched.current) return;
    const timer = setTimeout(() => {
      searched.current = query;
      void run(s.action, listValues());
    }, 300);
    return () => clearTimeout(timer);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [query]);
  useEffect(() => {
    searched.current = view?.search?.value ?? "";
  }, [pageKey, view?.search?.value]);

  const below = depth > 1 ? stack[depth - 2].title || (depth === 2 ? title : undefined) || t("settings-extensionview.back") : "";
  const back = depth > 1 && (
    <div className="-mb-3 flex items-center px-1">
      <Button tone="quiet" icon="chevronLeft" onClick={pop} className="-ml-2 max-w-full">
        <span className="truncate">{below}</span>
      </Button>
    </div>
  );
  if (unsupported) {
    if (embedded || compact) return null;
    const nothing = (
      <p className="rounded-card bg-surface px-4 py-6 text-center text-meta text-ink-3 shadow-card">{t("settings-extensionview.nothing_here")}</p>
    );
    // a pushed page that has nothing still goes back to the page below
    return back ? <div className="flex flex-col gap-6">{back}{nothing}</div> : nothing;
  }

  // a page that opens with a header (UI version 4) of the same title has its big title there: not said twice
  const first = view?.sections[0]?.items[0];
  const titled = view?.title || top.title || (depth === 1 ? title : undefined);
  const heading = first?.type === "header" && first.title === titled ? undefined : titled;
  const light = embedded || compact;
  return (
    <div className={cx("flex flex-col", compact ? "gap-1" : embedded ? "gap-3" : "gap-6")}>
      {back}
      {!light && (!bare || depth > 1) && heading && (
        <div className="flex items-center gap-2 px-1">
          <h2 className="min-w-0 flex-1 truncate text-card-title font-semibold text-ink">{heading}</h2>
          {loading && view && <Spinner />}
        </div>
      )}
      {view?.tabs && (
        <Tabs
          tabs={view.tabs}
          value={values[view.tabs.name] ?? view.tabs.value}
          busy={busy}
          onChoose={(v) => {
            const tb = view.tabs!;
            if (busy || v === (values[tb.name] ?? tb.value)) return;
            setValues((x) => ({ ...x, [tb.name]: v }));
            void run(tb.action, { ...listValues(), [tb.name]: v });
          }}
        />
      )}
      {view && (view.search || view.filter) && (
        <SearchFilterBar
          search={view.search}
          filter={view.filter}
          query={query}
          filterValue={view.filter ? values[view.filter.name] ?? view.filter.value ?? view.filter.choices[0]?.value ?? "" : ""}
          compact={compact}
          busy={busy}
          onQuery={setQuery}
          onFilter={(next) => {
            const f = view.filter!;
            setValues((x) => ({ ...x, [f.name]: next }));
            void run(f.action, { ...listValues(), [f.name]: next });
          }}
        />
      )}
      {!view && !error && (placeholder ?? (
        <div className={cx(compact ? "px-4 py-3" : embedded ? "py-2" : "rounded-card bg-surface px-4 py-3 shadow-card")}>
          <Loading />
        </div>
      ))}
      {error && compact && (
        <div className="flex items-center gap-2 px-4 py-2.5">
          <p className="min-w-0 flex-1 truncate text-label text-red" title={error}>
            {view ? t("settings-extensionview.update_failed_inline", { error }) : t("settings-extensionview.draw_failed_inline", { error })}
          </p>
          <Button tone="quiet" icon="retry" busy={loading} onClick={() => load()}>
            {t("settings-extensionview.retry")}
          </Button>
        </div>
      )}
      {error && !compact && (
        <div className={cx("flex flex-col items-center gap-2 px-6 text-center", embedded ? "rounded-control bg-inset py-4 shadow-hairline" : "rounded-card bg-surface py-8 shadow-card")}>
          <span className="flex size-9 items-center justify-center rounded-[10px] bg-red-tint text-red">
            <Icon name="extension" size={16} />
          </span>
          <p className="text-meta font-medium text-ink">{view ? t("settings-extensionview.update_failed") : t("settings-extensionview.draw_failed")}</p>
          <p className="max-w-[420px] text-label leading-relaxed break-words text-ink-3 select-text">{error}</p>
          <Button tone="secondary" icon="retry" busy={loading} onClick={() => load()}>
            {t("settings-extensionview.retry")}
          </Button>
        </div>
      )}
      {view && (
        <ReviewProvider view={isReview ? view : null} page={pageKey} fetch={fetchQuiet}>
          {isReview && <ReviewToolbar view={view} onHelp={() => setKeysOpen(true)} />}
          <ViewSections
            view={view}
            embedded={embedded}
            compact={compact}
            values={values}
            setValue={(k, v) => setValues((x) => ({ ...x, [k]: v }))}
            busy={busy}
            onPress={press}
            onChoose={choose}
            onMore={more}
            onAct={act}
            controls={controls}
            slow={slow}
            onControl={changeControl}
            onImageFailed={imageFailed}
          />
          {isReview && (
            <>
              <ReviewBar view={view} act={act} busy={busy} />
              <ReviewKeys onHelp={() => setKeysOpen(true)} />
              <KeysHelp open={keysOpen} onClose={() => setKeysOpen(false)} />
            </>
          )}
        </ReviewProvider>
      )}
      {confirming && (
        <Dialog
          open
          onClose={cancelConfirm}
          width={400}
          title={t("settings-extensionview.confirm_title")}
          footer={
            <>
              <Button tone="quiet" onClick={cancelConfirm}>
                {t("common.cancel")}
              </Button>
              <Button
                tone={confirming.destructive ? "danger" : "primary"}
                onClick={() => {
                  const { action: a, values: v, control, done } = confirming;
                  setConfirming(null);
                  if (control) applyControl(control.c, control.value);
                  else void run(a, v).then((ok) => done?.(ok));
                }}
              >
                {t("settings-extensionview.ok")}
              </Button>
            </>
          }
        >
          <p className="text-meta leading-relaxed whitespace-pre-line break-words text-ink-2">{confirming.action.confirm}</p>
        </Dialog>
      )}
    </div>
  );
}
