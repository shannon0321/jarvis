import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { formatDate, t } from "../../i18n";
import { ApiError, errorText } from "../../lib/api";
import { changeKnowledgeRule, readKnowledgeRules } from "../../lib/knowledge-store";
import { prefillPersona } from "../../lib/outbox";
import type { KnowledgeRule, KnowledgeRules as Rules } from "../../lib/types";
import { Button, Collapse, cx, Loading, Menu, toast } from "../../ui/atoms";
import { Chevron } from "../../ui/icons/IconTurn";
import { SearchField } from "../../ui/SearchField";
import { StatusMark } from "../../ui/StatusMark";
import { edgeMask, useEdgeFade } from "../chat/edge-fade";
import { Group, Row, SettingsHint } from "./SettingsParts";

/** A list of up to this many rules stands on one page; a longer one goes in pages of PAGE. */
const ONE_PAGE = 12;
const PAGE = 10;
/** From this many rules in force they can be searched and, with several scopes, filtered. */
const MANY = 8;
/** The scopes that have a pill of their own after "All"; a menu holds the rest. */
const PILLS = 4;

/** "所有工作", or the repository's name. */
const scopeName = (scope: string) => scope === "global" ? t("knowledge-settings.all_work") : scope.replace(/^repo:/, "");

/** The id of the card an answer was given on. */
const CARD = /^odc_[0-9a-f]+:\s*/;

/** What the owner said or picked, without the card's id. */
function said(quote: string): string {
  return CARD.test(quote) ? t("knowledge-settings.card_answer", { text: quote.replace(CARD, "") }) : t("knowledge-settings.you_said", { text: quote });
}

// A date without a time: read in UTC, so that no time zone turns it into the day before.
const day = (date: string) => formatDate(date, { month: "short", day: "numeric", timeZone: "UTC" });

/** The scopes of the rules and how many each has: all work first, then the repositories, the one with the most first. */
function scopesOf(rules: KnowledgeRule[]) {
  const counts = new Map<string, number>();
  for (const { applies_to } of rules) counts.set(applies_to, (counts.get(applies_to) ?? 0) + 1);
  return [...counts].map(([scope, count]) => ({ scope, count })).sort((a, b) =>
    Number(b.scope === "global") - Number(a.scope === "global") || b.count - a.count || scopeName(a.scope).localeCompare(scopeName(b.scope)));
}

/** Whether the rule, the owner's words behind it or its scope's name hold `needle`, which is in lower case. */
const holds = (rule: KnowledgeRule, needle: string) =>
  [rule.rule, scopeName(rule.applies_to), ...(rule.quotes ?? []).map((quote) => quote.replace(CARD, ""))]
    .some((text) => text.toLowerCase().includes(needle));

/** One rule on one line; a press opens what it rests on and what the owner can do with it. */
function RuleRow({ rule, ended, marked, scope, open, busy, onToggle, onAct }: {
  rule: KnowledgeRule; ended?: boolean; marked?: boolean; scope?: string; open: boolean; busy: boolean; onToggle: () => void; onAct: () => void;
}) {
  return (
    <li>
      <button type="button" aria-expanded={open} onClick={onToggle}
        className="flex min-h-10 w-full min-w-0 items-center gap-2.5 px-4 py-2 text-left text-meta transition-colors duration-(--dur-touch) hover:bg-hover active:bg-hover-2 focus-ring-inset pointer-coarse:min-h-11">
        <span className="flex min-w-0 flex-1 items-start gap-2.5">
          {marked && <span className="flex h-lh shrink-0 items-center"><StatusMark state="needs_you" size="sm" /></span>}
          <span className={cx("min-w-0 flex-1", ended ? "text-ink-3" : "text-ink", open ? "break-words" : "truncate max-sm:line-clamp-2 max-sm:break-words max-sm:whitespace-normal")}>{rule.rule}</span>
        </span>
        {scope && <span title={scope} className="inline-flex h-5.5 max-w-40 shrink-0 items-center rounded-chip bg-field px-2 text-label text-ink-3 max-sm:max-w-24">
          <span className="truncate">{scope}</span>
        </span>}
        <Chevron open={open} from="down" size={12} className="shrink-0 text-ink-3" />
      </button>
      <Collapse open={open} lazy>
        <div className={cx("flex flex-col gap-1.5 px-4 pt-0.5 pb-3 text-label text-ink-2", marked && "pl-8")}>
          {rule.quotes?.map((quote) => <p key={quote} className="break-words">{said(quote)}</p>)}
          {rule.disputed?.map((text) => <p key={text} className="break-words text-attention">{t("knowledge-settings.disputed", { text })}</p>)}
          <div className="mt-1 flex flex-wrap items-center justify-end gap-2">
            <span className="mr-auto text-ink-3">
              {[rule.since && t("knowledge-settings.since", { date: day(rule.since) }), rule.until && t("knowledge-settings.until", { date: day(rule.until) })].filter(Boolean).join(" · ")}
            </span>
            {!ended && <Button size="sm" icon="chat" onClick={() => void prefillPersona(t("knowledge-settings.edit_text", { scope: scopeName(rule.applies_to), rule: rule.rule }))}>
              {t("knowledge-settings.edit_in_chat")}
            </Button>}
            <Button size="sm" busy={busy} onClick={onAct}>
              {ended ? t("knowledge-settings.restore") : t("knowledge-settings.end")}
            </Button>
          </div>
        </div>
      </Collapse>
    </li>
  );
}

/** Rules on one card: past ONE_PAGE of them, in pages of PAGE with a bar that turns them. */
function RuleList({ rules, children }: { rules: KnowledgeRule[]; children: (rule: KnowledgeRule) => React.ReactNode }) {
  const [page, setPage] = useState(1);
  const paged = rules.length > ONE_PAGE;
  const pages = paged ? Math.ceil(rules.length / PAGE) : 1;
  const at = Math.min(page, pages); // the last rule of the last page may be gone
  return (
    <div>
      <ul className="divide-y divide-line">{(paged ? rules.slice((at - 1) * PAGE, at * PAGE) : rules).map(children)}</ul>
      {paged && (
        <div data-rule-pages className="flex items-center gap-2 border-t border-line px-4 py-2">
          <span className="min-w-0 flex-1 text-label text-ink-3 tabular-nums">{t("knowledge-settings.page_status", { page: at, pages, count: rules.length })}</span>
          <Button size="sm" disabled={at === 1} onClick={() => setPage(at - 1)}>{t("knowledge-settings.previous")}</Button>
          <Button size="sm" disabled={at === pages} onClick={() => setPage(at + 1)}>{t("knowledge-settings.next")}</Button>
        </div>
      )}
    </div>
  );
}

const pill = (on: boolean) => cx(
  "touch-hit inline-flex h-7 shrink-0 items-center gap-1.5 rounded-control px-2.5 text-meta whitespace-nowrap transition-colors duration-(--dur-touch) pointer-coarse:h-9",
  on ? "bg-accent-tint text-ink shadow-btn" : "text-ink-2 hover:bg-hover hover:text-ink active:bg-hover-2",
);

/** "All" and the scopes, each with how many rules it has. Past PILLS scopes a menu holds the rest and says which it picked.
 *  A wide window wraps them; a phone keeps one row that a finger slides, faded where there is more. */
function ScopeFilter({ scopes, total, picked, onPick }: { scopes: ReturnType<typeof scopesOf>; total: number; picked: string; onPick: (scope: string) => void }) {
  const [menu, setMenu] = useState<HTMLElement | null>(null);
  const rest = scopes.slice(PILLS);
  const away = rest.find((s) => s.scope === picked);
  const row = useRef<HTMLDivElement>(null);
  const { edges, measure } = useEdgeFade(row, [total, scopes.length, picked]);
  const mask = edgeMask(edges);
  // Slides a phone's row, never the page, until `pill` stands in its middle, clear of the fades: the pick a menu left at
  // its end, and whatever the keyboard reaches. A wrapped row has no box to slide, and ignores it.
  const slideTo = (pill: Element | null | undefined) => {
    const box = row.current;
    if (!box || !pill) return;
    const to = pill.getBoundingClientRect(), view = box.getBoundingClientRect();
    box.scrollLeft += to.left + to.width / 2 - view.left - view.width / 2;
  };
  useLayoutEffect(() => { if (picked) slideTo(row.current?.querySelector('[aria-pressed="true"]')); }, [picked]);
  const button = (scope: string, name: string, count: number) => (
    <button key={scope} type="button" aria-pressed={picked === scope} onClick={() => onPick(scope)} className={pill(picked === scope)}>
      <span className="max-w-40 truncate" title={name}>{name}</span>
      <span className="text-label text-ink-3 tabular-nums">{count}</span>
    </button>
  );
  return (
    <div role="group" aria-label={t("knowledge-settings.scope_filter")} className="flex max-w-full min-w-0 items-center gap-1 sm:flex-wrap">
      <div ref={row} onScroll={measure} onFocus={(e) => { if (e.target.matches(":focus-visible")) slideTo(e.target); }} style={{ maskImage: mask, WebkitMaskImage: mask }}
        className="-m-ring flex min-w-0 gap-1 overflow-x-auto p-ring scroll-p-ring scrollbar-none sm:contents">
        {button("", t("knowledge-settings.scope_all"), total)}
        {scopes.slice(0, PILLS).map((s) => button(s.scope, scopeName(s.scope), s.count))}
        {rest.length > 0 && <button type="button" data-more-scopes aria-haspopup="menu" aria-expanded={menu !== null} aria-pressed={away ? true : undefined}
          onClick={(e) => setMenu(menu ? null : e.currentTarget)} className={pill(away !== undefined)}>
          <span className="max-w-40 truncate">{away ? scopeName(away.scope) : t("knowledge-settings.more_scopes", { count: rest.length })}</span>
          {away && <span className="text-label text-ink-3 tabular-nums">{away.count}</span>}
          <Chevron open={menu !== null} from="down" size={12} className="text-ink-3" />
        </button>}
      </div>
      {menu && <Menu anchor={menu} width={264} onClose={() => setMenu(null)}
        items={rest.map((s) => ({ key: s.scope, label: scopeName(s.scope), hint: String(s.count), radio: true, checked: s.scope === picked, onSelect: () => onPick(s.scope) }))} />}
    </div>
  );
}

// The owner's standing rules, which Agents are handed with their work. Only the owner changes them: here one ends or is
// restored; a new or a changed one is said to the main conversation. However many there are, the page stays about a screen:
// the disputed ones stand first and apart, the others go in pages, the ended ones are folded away.
export function KnowledgeRules() {
  const [data, setData] = useState<Rules | null>(null);
  const [loadError, setLoadError] = useState("");
  const [retry, setRetry] = useState(0);
  const [open, setOpen] = useState("");
  const [showEnded, setShowEnded] = useState(false);
  const [busy, setBusy] = useState("");
  const [picked, setPicked] = useState("");
  const [query, setQuery] = useState("");

  useEffect(() => {
    const controller = new AbortController();
    readKnowledgeRules(controller.signal).then(
      (rules) => { if (!controller.signal.aborted) setData(rules); },
      (error: unknown) => {
        if (controller.signal.aborted) return;
        if (error instanceof ApiError && error.status === 404) setData({ rules: [], ended: [] }); // a hub without rules has none
        else setLoadError(errorText(error));
      },
    );
    return () => controller.abort();
  }, [retry]);

  const change = async (op: "end" | "restore", page: string) => {
    setBusy(page);
    try {
      setData(await changeKnowledgeRule({ op, page }));
      setOpen("");
      if (op === "end") {
        toast(t("knowledge-settings.ended_toast"), "ok", { label: t("knowledge-settings.undo"), run: () => void change("restore", page) });
      } else {
        toast(t("knowledge-settings.restored_toast"), "ok");
      }
    } catch (error) {
      toast(errorText(error), "error");
    } finally {
      setBusy("");
    }
  };

  if (!data && !loadError) return <Loading />;
  const rules = data?.rules ?? [], ended = data?.ended ?? [];
  const scopes = scopesOf(rules);
  const searchable = rules.length >= MANY, filterable = searchable && scopes.length >= 2;
  // a pick or a search whose control has left the page hides no rule
  const scope = filterable && scopes.some((s) => s.scope === picked) ? picked : "";
  const needle = searchable ? query.trim().toLowerCase() : "";
  const shown = rules.filter((rule) => (!scope || rule.applies_to === scope) && (!needle || holds(rule, needle)));
  const disputed = shown.filter((rule) => rule.disputed?.length), others = shown.filter((rule) => !rule.disputed?.length);
  const disputes = rules.filter((rule) => rule.disputed?.length).length;
  // a row names its scope while rules of several stand together
  const tagged = !scope && scopes.length >= 2;
  const endedTagged = new Set([...rules, ...ended].map((rule) => rule.applies_to)).size >= 2;
  const view = `${scope}\n${needle}`; // another pick or search starts the lists at their first page

  const row = (rule: KnowledgeRule, { tag, ...kind }: { tag: boolean; ended?: boolean; marked?: boolean }) => (
    <RuleRow key={rule.page} {...kind} rule={rule} scope={tag ? scopeName(rule.applies_to) : undefined}
      open={open === rule.page} busy={busy === rule.page}
      onToggle={() => setOpen((page) => page === rule.page ? "" : rule.page)}
      onAct={() => void change(kind.ended ? "restore" : "end", rule.page)} />
  );

  return (
    <>
      <div className="mb-3 flex items-center gap-3">
        <div className="flex min-w-0 flex-1 flex-wrap items-baseline gap-x-2 gap-y-0.5">
          <h2 className="text-sm font-semibold text-ink max-sm:hidden">{t("knowledge-settings.rules")}</h2>
          {rules.length > 0 && <p data-rule-summary className="text-label text-ink-3">
            <span className="whitespace-nowrap">{t("knowledge-settings.active_count", { count: rules.length })}</span>
            {" · "}<span className="whitespace-nowrap">{scopes.length === 1 ? scopeName(scopes[0].scope) : t("knowledge-settings.scope_count", { count: scopes.length })}</span>
            {disputes > 0 && <> · <span className="whitespace-nowrap text-attention">{t("knowledge-settings.review_count", { count: disputes })}</span></>}
          </p>}
        </div>
        <Button size="sm" icon="plus" onClick={() => void prefillPersona(t("knowledge-settings.new_rule_text"))}>
          {t("knowledge-settings.new_rule")}
        </Button>
      </div>

      {searchable && (
        <div className="mb-3 flex flex-wrap items-center gap-2">
          {filterable && <ScopeFilter scopes={scopes} total={rules.length} picked={scope} onPick={setPicked} />}
          <SearchField value={query} onChange={setQuery} placeholder={t("knowledge-settings.search")} className="min-w-48 flex-1 pointer-coarse:h-11" />
        </div>
      )}

      {loadError && <Group anchor="rules-error">
        <Row label={loadError}>
          <Button onClick={() => { setLoadError(""); setRetry((n) => n + 1); }}>{t("knowledge-settings.reload")}</Button>
        </Row>
      </Group>}
      {data && rules.length === 0 && <Group anchor="rules-empty"><SettingsHint>{t("knowledge-settings.rules_empty")}</SettingsHint></Group>}
      {needle && shown.length === 0 && <Group anchor="rules-no-match">
        <Row label={<span className="font-normal text-ink-3">{t("knowledge-settings.no_match")}</span>}>
          <Button size="sm" onClick={() => setQuery("")}>{t("knowledge-settings.clear_search")}</Button>
        </Row>
      </Group>}
      {disputed.length > 0 && <Group anchor="rules-disputed" title={<span className="text-attention">{t("knowledge-settings.review", { count: disputed.length })}</span>}>
        <RuleList key={view} rules={disputed}>{(rule) => row(rule, { tag: tagged, marked: true })}</RuleList>
      </Group>}
      {others.length > 0 && <Group anchor="rules" title={disputed.length > 0 ? t("knowledge-settings.others") : undefined}>
        <RuleList key={view} rules={others}>{(rule) => row(rule, { tag: tagged })}</RuleList>
      </Group>}
      {ended.length > 0 && <Group anchor="rules-ended">
        <div>
          <button type="button" aria-expanded={showEnded} onClick={() => setShowEnded((x) => !x)}
            className="flex min-h-10 w-full items-center gap-2.5 px-4 py-2 text-left text-meta text-ink-3 transition-colors duration-(--dur-touch) hover:bg-hover active:bg-hover-2 focus-ring-inset pointer-coarse:min-h-11">
            <span className="flex-1">{t("knowledge-settings.ended", { count: ended.length })}</span>
            <Chevron open={showEnded} from="down" size={12} className="shrink-0" />
          </button>
          <Collapse open={showEnded} lazy>
            <div className="border-t border-line">
              <RuleList rules={ended}>{(rule) => row(rule, { tag: endedTagged, ended: true })}</RuleList>
            </div>
          </Collapse>
        </div>
      </Group>}
    </>
  );
}
