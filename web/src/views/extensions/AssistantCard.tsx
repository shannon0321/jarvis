// The assistant's cards, drawn with the extensions' components (views/extensions/ViewBody.tsx):
// a ```persona-view block in a reply (its key `<item id>/<n>`, lib/assistant-blocks.ts), a live card in the feed
// (an earlier build's, drawn again in place at each version), and the older ```persona-card (drawn, nothing acts).
//
// Once answered, choice and form cards settle in place into a single compact confirmation bar (StreamSettledBar)
// showing what was chosen and any submitted field values, without emitting a synthetic user bubble in the chat.
import { createContext, lazy, Suspense, useContext, useMemo, useState } from "react";
import { assistantView, cardText } from "../../lib/assistant-view";
import { blockKey, blockOf, checkCard, openTarget, type OpenTarget } from "../../lib/assistant-blocks";
import { hasHtml, HTML_BRIDGE_FEATURE, WEB_HTML_RUNTIME_VERIFIED } from "../../lib/assistant-html";
import { conversationCards, draftKey, submitAction, updateDraft, useCards, type CardDraft } from "../../lib/assistant-views";
import type { ViewAction } from "../../lib/extension-wire";
import { fieldValues, numberProblem, readView, type UIAction, type UIItem, type UIView } from "../../lib/extension-ui";
import { openLink } from "../../lib/links";
import { ExtensionOwnerScope } from "../../lib/extension-owner";
import { useLinkManager } from "../../lib/manager-choice";
import { openPanel } from "../../lib/panel";
import { openTask } from "../../lib/handoff";
import { navigate } from "../../lib/router";
import { hubHas, useStore } from "../../lib/store";
import { INERT, ViewSections } from "./view-sections-lazy";
import { t } from "../../i18n";
import { Button, Collapse, cx, Dialog, toast } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { StreamSettledBar, type SettledBadge } from "../../ui/StreamCard";
import { CardConversation, CardItem } from "./assistant-card-context";
export { CardConversation, CardItem } from "./assistant-card-context";

/** The hub feature that says card answers, live cards and registered blocks are there. */
export const VIEWS_FEATURE = "assistant_views";

/** How deep push goes. */
const STACK_MOST = 4;

/** Whether html components run here: WEB_HTML_RUNTIME_VERIFIED (dev pages and tests may set it for themselves). */
export const HtmlRuntime = createContext<boolean>(WEB_HTML_RUNTIME_VERIFIED);

const HtmlCard = lazy(() => import("./HtmlCard"));

/** Data-heavy item types that remain visible above the settled bar even after an action on the card is answered. */
const DATA_DISPLAY_TYPES = new Set(["chart", "graph", "stat_grid", "metric", "progress", "html", "table", "code", "diff"]);

/** A card's html components run when the runtime may, the hub has the bridge (assistant_html_bridge), and the card is
 *  one the hub keeps (a conversation and a key). Otherwise the whole card is its fallback. */
function useHtmlRuns(keyed: boolean): boolean {
  const verified = useContext(HtmlRuntime);
  const hubAllows = useStore((s) => hubHas(s.features, HTML_BRIDGE_FEATURE));
  return verified && hubAllows && keyed;
}

export function AssistantCard({ lang, code, fallback }: { lang: string; code: string; fallback: React.ReactNode }) {
  const conversation = useContext(CardConversation);
  const item = useContext(CardItem);
  const block = lang === "persona-card" || !item ? undefined : blockOf(item.text, code);
  const htmlRuns = useHtmlRuns(!!conversation && !!block && !!item);
  if (lang === "persona-card") return <LegacyCard lang={lang} code={code} fallback={fallback} />;
  const checked = checkCard(code);
  if ("problem" in checked) return checked.fallback ? <FallbackCard text={checked.fallback} /> : <>{fallback}</>;
  const fb = String(checked.raw.fallback);
  if (block && (!block.complete || block.index >= 3)) return <FallbackCard text={fb} />;
  if (hasHtml(checked.raw) && !htmlRuns) return <HtmlFallback text={fb} title={typeof checked.raw.title === "string" ? checked.raw.title : undefined} />;
  return <CardBody raw={checked.raw} conversation={conversation} cardKey={block && item ? blockKey(item.id, block.index) : ""} version={1} htmlRuns={htmlRuns} />;
}

function LegacyCard({ lang, code, fallback }: { lang: string; code: string; fallback: React.ReactNode }) {
  const view = useMemo(() => assistantView(lang, code), [lang, code]);
  const words = useMemo(() => (view ? null : cardText(code)), [view, code]);
  if (!view) return words ? <FallbackCard text={words} /> : <>{fallback}</>;
  return (
    <div className="card-ui my-1.5 flex flex-col gap-2 text-meta leading-normal" data-assistant-card={lang}>
      {view.title && <p className="px-0.5 text-meta font-medium text-ink">{view.title}</p>}
      <ViewSections view={view} dense {...INERT} />
    </div>
  );
}

/** A card that cannot be drawn here: its plain-text fallback. */
function FallbackCard({ text }: { text: string }) {
  return (
    <div className="card-ui my-1.5 rounded-card bg-surface px-3 py-2 shadow-card" data-assistant-card="fallback">
      <p className="text-meta leading-relaxed whitespace-pre-wrap break-words text-ink select-text">{text}</p>
    </div>
  );
}

/** A card with an html component: the frame says the assistant drew it and that the web shows its words instead. */
function HtmlFallback({ text, title }: { text: string; title?: string }) {
  return (
    <div className="card-ui my-1.5 overflow-hidden rounded-card bg-surface shadow-card" data-assistant-card="html-fallback">
      <div className="flex items-center gap-2 border-b border-line px-3 py-1.5 text-submeta text-ink-3">
        <Icon name="read" size={12} className="shrink-0" />
        <span className="min-w-0 flex-1 truncate">{title ? t("ui-assistantcard.html_frame_titled", { title }) : t("ui-assistantcard.html_frame")}</span>
        <span className="shrink-0 truncate">{t("ui-assistantcard.html_not_run")}</span>
      </div>
      <p className="px-3 py-2 text-meta leading-relaxed whitespace-pre-wrap break-words text-ink select-text">{text}</p>
    </div>
  );
}

function HtmlItem(p: { item: UIItem; conversation: string; cardKey: string; version: number; page: string; fallback: string }) {
  return p.item.key ? <Suspense fallback={null}><HtmlCard {...p} /></Suspense> : <HtmlFallback text={p.fallback} title={p.item.title} />;
}

// ── the card ──

interface CardAction {
  reply?: string;
  open?: string;
  page?: string;
  pop?: boolean;
  confirm?: string;
  submit?: boolean;
}

const isObject = (v: unknown): v is Record<string, unknown> => typeof v === "object" && v !== null && !Array.isArray(v);

function cardActions(raw: Record<string, unknown>): Map<string, CardAction> {
  const out = new Map<string, CardAction>();
  const pages = [raw, ...Object.values(isObject(raw.pages) ? raw.pages : {})];
  for (const page of pages) {
    for (const s of isObject(page) && Array.isArray(page.sections) ? page.sections : []) {
      for (const it of isObject(s) && Array.isArray(s.items) ? s.items : []) {
        if (!isObject(it)) continue;
        for (const a of [it.action, isObject(it.button) ? it.button.action : undefined]) {
          if (!isObject(a) || typeof a.id !== "string") continue;
          const push = isObject(a.push) ? a.push : undefined;
          out.set(a.id, {
            ...(typeof a.reply === "string" && a.reply ? { reply: a.reply } : {}),
            ...(typeof a.open === "string" && a.open ? { open: a.open } : {}),
            ...(push && typeof push.page === "string" ? { page: push.page } : {}),
            ...(a.pop === true ? { pop: true } : {}),
            ...(typeof a.confirm === "string" && a.confirm.trim() ? { confirm: a.confirm } : {}),
            ...(a.submit === true ? { submit: true } : {}),
          });
        }
      }
    }
  }
  return out;
}

function pageView(raw: Record<string, unknown>, name: string, html: boolean): UIView | null {
  const page = name ? (isObject(raw.pages) ? raw.pages[name] : undefined) : raw;
  if (!isObject(page)) return null;
  try {
    return readView(typeof page.type === "string" ? { sections: [{ items: [page] }] } : page, { html });
  } catch {
    return null;
  }
}

function replyValues(view: UIView, values: Record<string, string>, a: UIAction, sem: CardAction, chosen?: { item: UIItem; value: string }): Record<string, string> {
  if (chosen?.item.name) return { [chosen.item.name]: chosen.value };
  if (!sem.submit) return {};
  const start = fieldValues(view);
  const out: Record<string, string> = {};
  for (const s of view.sections) for (const it of s.items) if (it.type === "field" && it.name) out[it.name] = values[it.name] ?? start[it.name] ?? "";
  if (view.search && (sem.submit || view.search.action.id === a.id)) out.q = values.q ?? view.search.value ?? "";
  if (view.filter) out[view.filter.name] = values[view.filter.name] ?? view.filter.value ?? view.filter.choices[0]?.value ?? "";
  return out;
}

function hasDataDisplay(view: UIView): boolean {
  return view.sections.some((s) => s.items.some((it) => DATA_DISPLAY_TYPES.has(it.type)));
}

function settledSelectionOf(view: UIView, answer: ViewAction, actions: Map<string, CardAction>, rootTitle?: string): { summary?: string; badges: SettledBadge[] } {
  if (answer.kind === "html") {
    const firstLine = answer.text?.trim().split(/\r?\n/)[0]?.trim();
    return { summary: firstLine || rootTitle, badges: [] };
  }
  const sem = actions.get(answer.action);
  let actionItem: UIItem | undefined;
  for (const s of view.sections) {
    for (const it of s.items) {
      if (it.action?.id === answer.action || it.button?.action.id === answer.action) {
        actionItem = it;
        break;
      }
    }
    if (actionItem) break;
  }

  const submitted = answer.values ?? {};
  let skipField: string | undefined;
  let summary: string | undefined;

  if (actionItem?.type === "segmented" && actionItem.name) {
    const val = submitted[actionItem.name] ?? "";
    const match = actionItem.choices?.find((c) => c.value === val);
    summary = match?.title || val || actionItem.label;
    skipField = actionItem.name;
  } else if (!sem?.submit) {
    summary = actionItem?.title || actionItem?.button?.title || sem?.reply?.split(/\r?\n/)[0]?.trim();
  } else {
    summary = view.title || rootTitle || actionItem?.title || sem?.reply?.split(/\r?\n/)[0]?.trim();
  }

  const badges: SettledBadge[] = [];
  for (const [name, rawVal] of Object.entries(submitted)) {
    if (name === skipField || !rawVal.trim()) continue;
    let field: UIItem | undefined;
    for (const s of view.sections) {
      for (const it of s.items) {
        if (it.name === name) {
          field = it;
          break;
        }
      }
      if (field) break;
    }
    const label = field?.label || name;
    let display = rawVal;
    if (field?.kind === "choice" || field?.type === "segmented") {
      display = field.choices?.find((c) => c.value === rawVal)?.title || rawVal;
    } else if (field?.kind === "toggle") {
      display = rawVal === "true" ? t("chat-interactions.yes") : t("chat-interactions.no");
    }
    badges.push({ label, value: display });
  }
  return { summary, badges };
}

interface Asking {
  action: UIAction;
  sem: CardAction;
  page: string;
  values: Record<string, string>;
  version: number;
}

const NO_DRAFT: CardDraft = { values: {}, stack: [] };

function CardBody({ raw, conversation, cardKey, version, htmlRuns }: { raw: Record<string, unknown>; conversation: string; cardKey: string; version: number; htmlRuns?: boolean }) {
  const manager = useLinkManager();
  const takesAnswers = useStore((s) => hubHas(s.features, VIEWS_FEATURE));
  const keyed = !!conversation && !!cardKey;
  const registered = useCards((s) => keyed && !!conversationCards(conversation, s).blocks[cardKey]);
  const answer: ViewAction | undefined = useCards((s) => (keyed ? conversationCards(conversation, s).actions[cardKey] : undefined));
  const stored = useCards((s) => (keyed ? s.drafts[draftKey(conversation, cardKey, s.hub)] : undefined));
  const [own, setOwn] = useState<CardDraft>(NO_DRAFT);
  const draft = keyed ? (stored ?? NO_DRAFT) : own;
  const patch = (f: (d: CardDraft) => CardDraft) => (keyed ? updateDraft(conversation, cardKey, f) : setOwn(f));
  const [asking, setAsking] = useState<Asking | null>(null);
  const [settledOpen, setSettledOpen] = useState(false);

  const actions = useMemo(() => cardActions(raw), [raw]);
  const pages = isObject(raw.pages) ? raw.pages : {};
  const stack: string[] = [];
  for (const p of draft.stack) if (p in pages) stack.push(p);
  else break;
  const page = stack.at(-1) ?? "";
  const view = useMemo(() => pageView(raw, page, !!htmlRuns), [raw, page, htmlRuns]);
  const answeredPageView = useMemo(
    () => (answer ? pageView(raw, answer.page ?? "", !!htmlRuns) ?? view : null),
    [raw, answer, htmlRuns, view],
  );
  const rootTitle = typeof raw.title === "string" ? raw.title : undefined;
  if (!view) return <FallbackCard text={String(raw.fallback ?? "")} />;

  const answered = !!answer;
  const values = answered && (answer.page ?? "") === page ? { ...fieldValues(view), ...(answer.values ?? {}) } : { ...fieldValues(view), ...draft.values };
  const sending = draft.sending;
  const canReply = keyed && registered && takesAnswers && !answered && !sending?.inFlight;
  const canPress = (a: UIAction) => {
    const sem = actions.get(a.id);
    if (!sem) return false;
    if (sem.reply) return canReply;
    return true;
  };

  const go = (a: UIAction, chosen?: { item: UIItem; value: string }) => {
    const sem = actions.get(a.id);
    if (!sem) return;
    if (sem.pop) return patch((d) => ({ ...d, stack: stack.slice(0, -1) }));
    if (sem.page) return stack.length < STACK_MOST && patch((d) => ({ ...d, stack: [...stack, sem.page!] }));
    if (sem.open) return openTargetOf(sem.open, manager);
    if (!sem.reply || !canReply) return;
    const sent = replyValues(view, values, a, sem, chosen);
    const bad = Object.entries(sent).find(([name]) => view.sections.some((s) => s.items.some((it) => it.type === "field" && it.name === name && it.kind === "number")) && numberProblem(sent[name]));
    if (bad) return patch((d) => ({ ...d, error: t("ui-assistantcard.check_number") }));
    if (sem.confirm || draft.changed) return setAsking({ action: a, sem, page, values: sent, version });
    void send({ action: a, sem, page, values: sent, version }, false);
  };

  const send = async (x: Asking, confirmed: boolean) => {
    const out = await submitAction(conversation, cardKey, { action: x.action.id, page: x.page, values: x.values, expectedVersion: x.version, confirmed });
    if (out === "changed") toast(t("ui-assistantcard.changed_toast"));
    if (out === "answered_elsewhere") toast(t("ui-assistantcard.elsewhere"));
  };

  const retry = () => {
    if (!sending || sending.inFlight) return;
    const a = { id: sending.action };
    void send({ action: a, sem: actions.get(a.id) ?? {}, page: sending.page, values: sending.values, version: sending.expectedVersion }, sending.confirmed);
  };

  const title = view.title ?? rootTitle;
  const replies = [...actions.values()].some((a) => a.reply);
  const hint = !keyed || !replies || answered ? undefined : !registered ? "waiting" : !takesAnswers ? "unsupported" : undefined;

  const collapsesWhenAnswered = answered && !hasDataDisplay(view);
  const settled = answer ? settledSelectionOf(answeredPageView ?? view, answer, actions, rootTitle) : null;
  const settledTone = answer?.status === "failed" ? "failed" : answer?.status === "pending" ? "pending" : "settled";
  const settledLabel =
    answer?.status === "failed"
      ? t("ui-assistantcard.status_failed")
      : answer?.status === "pending"
        ? t("ui-assistantcard.status_pending")
        : t("ui-assistantcard.chosen");
  const settledNote = [
    answer && answer.status !== "failed" && answer.status !== "pending" ? t("ui-assistantcard.status_sent") : "",
    draft.elsewhere && answer ? t("ui-assistantcard.elsewhere_short") : "",
  ].filter(Boolean).join(" · ") || undefined;

  const sectionsContent = (
    <>
      {(title || stack.length > 0) && (
        <div className="flex min-w-0 items-center gap-1 px-0.5">
          {stack.length > 0 && (
            <Button size="sm" tone="quiet" icon="chevronLeft" onClick={() => patch((d) => ({ ...d, stack: stack.slice(0, -1) }))} className="-ml-1.5 shrink-0">
              <span className="truncate">{t("ui-assistantcard.back")}</span>
            </Button>
          )}
          {title && <p className="min-w-0 flex-1 truncate text-meta font-medium text-ink">{title}</p>}
        </div>
      )}
      <ViewSections
        view={view}
        dense
        values={values}
        setValue={(name, v) => !answered && patch((d) => ({ ...d, values: { ...d.values, [name]: v }, error: undefined }))}
        busy={sending?.inFlight ? sending.action : ""}
        onPress={(a) => go(a)}
        onChoose={(it, v) => {
          if (answered) return;
          patch((d) => ({ ...d, values: { ...d.values, [it.name ?? ""]: v } }));
          if (it.action) go(it.action, { item: it, value: v });
        }}
        canPress={canPress}
        chosen={answer && answer.kind !== "html" ? answer.action : undefined}
        locked={answered || !!sending?.inFlight}
        renderHtml={htmlRuns ? (it) => <HtmlItem key={`${cardKey}/${version}/${page}/${it.key ?? ""}`} item={it} conversation={conversation} cardKey={cardKey} version={version} page={page} fallback={String(raw.fallback ?? "")} /> : undefined}
      />
    </>
  );

  return (
    <ExtensionOwnerScope owner={`${conversation}/${cardKey}`}>
      <div className="card-ui my-1.5 flex flex-col gap-2 text-meta leading-normal" data-assistant-card="persona-view" data-card-key={keyed ? cardKey : undefined} data-card-version={version}>
        {collapsesWhenAnswered && settled ? (
          <>
            <StreamSettledBar
              label={settledLabel}
              summary={settled.summary}
              badges={settled.badges}
              tone={settledTone}
              note={settledNote}
              expanded={settledOpen}
              onToggleExpand={() => setSettledOpen((o) => !o)}
              data={{ "data-card-settled": answer?.action }}
            />
            <Collapse open={settledOpen} lazy>
              <div className="pt-1">{sectionsContent}</div>
            </Collapse>
          </>
        ) : (
          <>
            {sectionsContent}
            {answered && settled ? (
              <StreamSettledBar
                label={settledLabel}
                summary={settled.summary}
                badges={settled.badges}
                tone={settledTone}
                note={settledNote}
                data={{ "data-card-settled": answer?.action }}
              />
            ) : (
              <CardStatus draft={draft} hint={hint} onRetry={retry} />
            )}
          </>
        )}
        {asking && (
          <Dialog
            open
            onClose={() => setAsking(null)}
            width={420}
            title={t("ui-assistantcard.confirm_title")}
            footer={
              <>
                <Button size="sm" tone="quiet" onClick={() => setAsking(null)}>
                  <span className="truncate">{t("common.cancel")}</span>
                </Button>
                <Button
                  size="sm"
                  tone="primary"
                  onClick={() => {
                    const x = asking;
                    setAsking(null);
                    void send(x, true);
                  }}
                >
                  <span className="truncate">{t("ui-assistantcard.send")}</span>
                </Button>
              </>
            }
          >
            <div className="flex flex-col gap-2 text-meta leading-relaxed break-words text-ink-2">
              {draft.changed && <p className="text-orange">{t("ui-assistantcard.changed_confirm")}</p>}
              {asking.sem.confirm && <p>{asking.sem.confirm}</p>}
              <p className="text-label text-ink-3">{t("ui-assistantcard.will_send")}</p>
              <p className="rounded-control bg-inset px-3 py-2 whitespace-pre-wrap text-ink shadow-hairline select-text">
                {replyPreview(asking.sem.reply ?? "", view, asking.values)}
              </p>
            </div>
          </Dialog>
        )}
      </div>
    </ExtensionOwnerScope>
  );
}

/** The message as the hub will write it (viewReplyMessage): the reply, then a line per value, by name. */
function replyPreview(reply: string, view: UIView, values: Record<string, string>): string {
  const names = Object.keys(values).sort();
  return [reply, ...names.map((k) => `${labelOf(view, k)}：${values[k]}`)].join("\n"); // i18n-ignore: the hub's own format
}

const labelOf = (view: UIView, name: string) => {
  for (const s of view.sections) for (const it of s.items) if (it.name === name) return it.label || name;
  return name;
};

/** Under an unanswered card: what became of an in-flight submit, or why it cannot be given yet. */
function CardStatus({ draft, hint, onRetry }: { draft: CardDraft; hint?: "waiting" | "unsupported"; onRetry: () => void }) {
  let line: React.ReactNode = null;
  let tone = "text-ink-3";
  if (draft.sending?.inFlight) line = t("ui-assistantcard.sending");
  else if (draft.error) {
    tone = "text-red";
    line = draft.error;
  } else if (draft.changed) {
    tone = "text-orange";
    line = t("ui-assistantcard.changed");
  } else if (hint) line = t(hint === "waiting" ? "ui-assistantcard.waiting" : "ui-assistantcard.unsupported");
  if (!line) return null;
  const retry = Boolean(draft.sending && !draft.sending.inFlight);
  return (
    <div className={cx("flex min-w-0 items-center gap-2 px-0.5 text-submeta", tone)} role="status">
      <span className="min-w-0 flex-1 truncate" title={typeof line === "string" ? line : undefined}>{line}</span>
      {retry && (
        <Button size="sm" tone="quiet" icon="retry" onClick={onRetry} className="shrink-0">
          <span className="truncate">{t("ui-assistantcard.retry")}</span>
        </Button>
      )}
    </div>
  );
}

export function openTargetOf(target: string, manager?: string) {
  const to: OpenTarget | undefined = openTarget(target);
  switch (to?.kind) {
    case "web":
      openLink(to.url, undefined, manager);
      return;
    case "session":
      navigate({ name: "session", mid: to.mid, sid: to.sid });
      return;
    case "task":
      openTask(to.id);
      return;
    case "file":
      openPanel({ kind: "file", mid: to.mid, path: to.path });
      return;
    default:
      toast(t("ui-assistantcard.cannot_open"), "error");
  }
}
