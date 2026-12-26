// An extension's View (docs/extensions/extensions.md "Declarative UI" "UI slots" "Navigation"), loaded and carried out: an extension page in
// Settings › Extensions or from the sidebar, a section on a launcher's or a machine's page, a card on "Extension cards", an inbox item's body.
// How the items look is views/extensions/ViewBody.tsx. Logic in lib/extension-ui.ts.
import { Suspense, useCallback, useEffect, useMemo, useRef, useState, useSyncExternalStore } from "react";
import { currentLanguage, t } from "../../i18n";
import { credentialOwner, getToken, onCredentialChange } from "../../lib/api";
import { wideView } from "../../lib/code-view";
import { fieldValues, UI_VERSION, type UIView } from "../../lib/extension-ui";
import { canTryUIStream } from "../../lib/extension-ui-stream-gate";
import { keepView, NATIVE_UI_VERSION, readKeptView } from "../../lib/extension-view-cache";
import { lazyPage } from "../../lib/lazy-page";
import { defaultKnown, defaultManager, otherManager, useKnownDefault } from "../../lib/manager-choice";
import { appSocketReady, onAppSocket, onHubEvent, useStore } from "../../lib/store";
import { Loading, Spinner } from "../../ui/atoms";
import { NATIVE, NativeTabs } from "../../ui/ExtensionNative";
import { INERT, ViewSections } from "../extensions/ViewBody";
import { PageBoundary } from "../PageBoundary";
import { SearchFilterBar, Tabs } from "./extension-view/ExtensionSearchTabs";
import { LegacyExtensionUI } from "./extension-view/LegacyExtensionUI";

export { LauncherExtensionSections } from "./extension-view/LauncherExtensionSections";
export { LegacyExtensionUI, pageHref } from "./extension-view/LegacyExtensionUI";

const HELLO_NEGOTIATION_MS = 5000;
const NOOP = () => {};

// Pages that fell back from the native UI stream to HTTP in this session: reopen over HTTP immediately instead of
// repeating the stream-open round-trip (cleared on credential changes or extension lifecycle updates).
const httpFallbacks = new Set<string>();
let fallbackResetWired = false;
function wireFallbackReset() {
  if (fallbackResetWired) return;
  fallbackResetWired = true;
  if (typeof onCredentialChange === "function") onCredentialChange(() => httpFallbacks.clear());
  if (typeof onHubEvent === "function") onHubEvent("extensions", () => httpFallbacks.clear());
}

// The native stream page and its schema validator are a chunk of their own: most pages are drawn over HTTP and never need it.
const NativeExtensionUI = lazyPage(() => import("./NativeExtensionUI").then((m) => m.NativeExtensionUI));

/**
 * Loads and draws one of an extension's views. `embedded`: inside another page (a launcher's), lighter, and gone when the
 * extension says the launcher is not its (404 unsupported) instead of showing an error. `compact`: a card, no
 * chrome of its own, small charts. `bare`: no heading of its own (the page around it has one). `onFailed`: the first
 * draw failed (no view yet), and the page around it shows something else instead of the error. `revision`: what it is
 * drawn for changed (an inbox item took new messages): drawn again, the fields typed into kept. `onOpenSource`: a press
 * opened the inbox item's own source page (persona://inbox/<context.item>/source). `pages`: where a pushed page goes —
 * on this view's own stack (`stack`, the default; with `history`, the browser's back pops it), or the full page of it
 * (`open`, the default for a card and a section inside another page). `state`: the first page's state (a full page opened by a push).
 */
export function ExtensionUI({ remember, ...props }: Parameters<typeof LegacyExtensionUI>[0] & {
  /** A full page, or a card (`compact`, #11091): drawn at once from its last view while the extension draws
   *  it again (lib/extension-view-cache.ts). */
  remember?: boolean;
}) {
  const supported = useStore((s) => canTryUIStream(s.features));
  const known = useStore((s) => s.features.length > 0);
  const defaultId = useKnownDefault();
  const group = useStore((s) => s.mesh?.find((h) => h.self)?.hub_id) ?? (typeof location !== "undefined" ? location.origin : "offline");
  const owner = typeof localStorage !== "undefined" ? credentialOwner() : "offline";
  const ready = useSyncExternalStore(onAppSocket, appSocketReady, appSocketReady);
  const negotiated = useRef(false);
  const [legacyNegotiation, setLegacyNegotiation] = useState(false);
  if (ready) negotiated.current = true;
  // System/embedded slots remain full fitted snapshots. Old hubs keep the exact existing component.
  // Another manager's extension draws over HTTP, which names its manager on each request.
  const baseHttp = legacyNegotiation || !supported || props.embedded || props.compact || otherManager(props.manager);
  // The page's last view, until it is drawn again: one drawn with a UI version it may be drawn with now (before the hello
  // either; over the socket also HTTP's, which a page the socket cannot draw falls back to) by the default's extension
  // (before the roster, the last one drawn).
  const page = remember ? JSON.stringify([props.extension, props.ui, props.state ?? "", currentLanguage()]) : "";
  const httpOnly = known && baseHttp;
  const kept = useMemo(() => {
    if (!page) return null;
    const [extension, ui, state, language] = JSON.parse(page) as string[];
    return readKeptView({ extension, ui, state, language }, httpOnly ? [UI_VERSION] : [NATIVE_UI_VERSION, UI_VERSION], defaultId || undefined);
  }, [page, httpOnly, defaultId]);
  // Pages whose last render used HTTP (cached with UI_VERSION) or that already fell back to HTTP in this session start
  // their HTTP render immediately instead of waiting for WebSocket hello, GET /managers, and a failing stream probe.
  const fallbackKey = JSON.stringify([owner, group, props.extension, props.ui]);
  const knownHttp = kept?.key.version === UI_VERSION || httpFallbacks.has(fallbackKey);
  const mountKey = JSON.stringify([owner, group, props.extension, props.ui, props.state ?? "", props.manager ?? ""]);
  const httpLocked = useRef("");
  const lockedHttp = httpLocked.current === mountKey;
  const http = lockedHttp || baseHttp || knownHttp;
  const waitingHello = !lockedHttp && !knownHttp && !props.embedded && !props.compact && typeof localStorage !== "undefined" && !!getToken() && !ready && !negotiated.current;
  useEffect(() => {
    if (!waitingHello || legacyNegotiation) return;
    const timer = setTimeout(() => setLegacyNegotiation(true), HELLO_NEGOTIATION_MS);
    return () => clearTimeout(timer);
  }, [waitingHello, legacyNegotiation]);
  const placeholder = kept ? <KeptView view={kept.view} native={kept.key.version === NATIVE_UI_VERSION} compact={props.compact} bare={props.bare} title={props.title} onWide={props.onWide} /> : undefined;
  const onView = useCallback((view: UIView, version: number, manager = defaultId || (defaultKnown() ? defaultManager() : "")) => {
    if (!page || !manager) return;
    const [extension, ui, state, language] = JSON.parse(page) as string[];
    keepView({ extension, ui, state, language, version, manager }, view);
  }, [page, defaultId]);
  const onLegacyFallback = useCallback(() => {
    wireFallbackReset();
    httpFallbacks.add(fallbackKey);
  }, [fallbackKey]);
  const keeps = page ? { placeholder, onView } : {};
  // Bound initial negotiation when HTTP works but WebSocket upgrades do not. Once HTTP
  // mounts, retain it even if a late hello arrives: never allocate a second source page.
  if (waitingHello && !legacyNegotiation) return placeholder ?? <Loading />;
  if (http) {
    httpLocked.current = mountKey;
    return <LegacyExtensionUI {...props} {...keeps} />;
  }
  return (
    <PageBoundary page={`extension:${props.extension}/${props.ui}`}>
      <Suspense fallback={placeholder ?? <Loading />}>
        <NativeExtensionUI key={JSON.stringify([owner, group, props.extension, props.ui, props.state ?? ""])} {...props} {...keeps} onLegacyFallback={onLegacyFallback} legacy={(page) => <LegacyExtensionUI {...page} />} />
      </Suspense>
    </PageBoundary>
  );
}

/** The page's last view while its extension draws it again: as it was, as
 *  wide, with its View-level tabs, search and filter intact, but nothing in it can be pressed or focused, and a quiet
 *  "Updating" in the page's top margin, so nothing moves when the drawing replaces it. `native`: drawn over the socket,
 *  which titles the page itself. `compact`: a card's (#11091), its sections laid out as the drawing's own in the card's
 *  column (`contents`), "Updating" for screen readers only: the card's heading marks it (OverviewCard, by `data-kept-view`). */
function KeptView({ view, native, compact, bare, title, onWide }: { view: UIView; native: boolean; compact?: boolean; bare?: boolean; title?: string; onWide?: (wide: boolean) => void }) {
  const wide = wideView(view);
  useEffect(() => onWide?.(wide), [wide, onWide]);
  const values = useMemo(() => fieldValues(view), [view]);
  const first = view.sections[0]?.items[0];
  const titled = view.title || title;
  const heading = first?.type === "header" && first.title === titled ? undefined : titled;
  const filterValue = view.filter ? view.filter.value ?? view.filter.choices[0]?.value ?? "" : "";
  if (compact)
    return (
      <div className="contents" data-kept-view>
        <p role="status" className="sr-only">{t("settings-extensionview.updating")}</p>
        <div inert aria-busy="true" className="contents">
          {view.tabs && <Tabs tabs={view.tabs} value={view.tabs.value} busy="" onChoose={NOOP} />}
          {(view.search || view.filter) && (
            <SearchFilterBar search={view.search} filter={view.filter} query={view.search?.value ?? ""} filterValue={filterValue} compact busy="" onQuery={NOOP} onFilter={NOOP} />
          )}
          <ViewSections view={view} compact {...INERT} values={values} />
        </div>
      </div>
    );
  return (
    <div className="relative" data-kept-view>
      <p role="status" className="absolute right-1 -top-5 flex items-center gap-1.5 text-label text-ink-3">
        <Spinner size={10} />
        {t("settings-extensionview.updating")}
      </p>
      <div inert aria-busy="true" className={native ? NATIVE.page : "flex flex-col gap-6"}>
        {native ? (
          <>
            {view.title !== undefined && <h2 className="text-xl font-semibold text-ink">{view.title}</h2>}
            {view.tabs && <NativeTabs name={view.tabs.name} items={view.tabs.items} value={view.tabs.value} disabled onChoose={NOOP} />}
            {(view.search || view.filter) && (
              <div className="flex flex-wrap items-center gap-2">
                {view.search && (
                  <input
                    type="search"
                    aria-label={view.search.placeholder ?? t("settings-extensionview.search")}
                    placeholder={view.search.placeholder}
                    className={NATIVE.field}
                    value={view.search.value ?? ""}
                    disabled
                    onChange={NOOP}
                  />
                )}
                {view.filter && (
                  <select aria-label={view.filter.title ?? view.filter.name} className={NATIVE.field} value={filterValue} disabled onChange={NOOP}>
                    {view.filter.choices.map((it) => (
                      <option key={it.value} value={it.value}>
                        {it.title ?? it.value}
                      </option>
                    ))}
                  </select>
                )}
              </div>
            )}
          </>
        ) : (
          <>
            {!bare && heading && (
              <div className="flex items-center gap-2 px-1">
                <h2 className="min-w-0 flex-1 truncate text-card-title font-semibold text-ink">{heading}</h2>
              </div>
            )}
            {view.tabs && <Tabs tabs={view.tabs} value={view.tabs.value} busy="" onChoose={NOOP} />}
            {(view.search || view.filter) && (
              <SearchFilterBar search={view.search} filter={view.filter} query={view.search?.value ?? ""} filterValue={filterValue} busy="" onQuery={NOOP} onFilter={NOOP} />
            )}
          </>
        )}
        <ViewSections view={view} {...INERT} values={values} />
      </div>
    </div>
  );
}
