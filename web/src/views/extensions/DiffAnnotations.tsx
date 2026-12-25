import { useMemo } from "react";
import { splitSuggestions, suggestionBlock } from "../../lib/code-review";
import type { Comment, Thread } from "../../lib/code-view";
import { toneOf, type UIAction } from "../../lib/extension-ui";
import { ago } from "../../lib/format";
import { exactTime } from "../../lib/relative-time";
import { t } from "../../i18n";
import { Button, cx, Spinner } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { Chevron } from "../../ui/icons/IconTurn";
import { Pill } from "../settings/SettingsParts";
import { Avatar, Box, LH, PILL, whenDone, type CodeHandlers } from "./CodeViews";
import { ViewMarkdown } from "./ViewBody";
import { scopeLocal, useNativeState, type NativeLocal } from "./native-state";
import { useReview } from "./review-context";
import { signCls } from "./DiffRows";
import type { LinePick } from "./use-diff-selection";

/** A suggestion in a comment: the lines it is on, and what it would make them. */
function Suggestion({ from, to }: { from: string[]; to: string[] }) {
  return (
    <div className="mx-4 my-2 overflow-hidden rounded-control font-mono text-[12px] shadow-hairline" style={{ lineHeight: `${LH}px` }}>
      <div className="flex items-center gap-1.5 border-b border-line bg-surface px-3 py-1 font-sans text-[11.5px] text-ink-3">
        <Icon name="pencil" size={11} />
        {t("extensions-review.suggested_change")}
      </div>
      <div className="overflow-x-auto">
        <div className="min-w-max">
          {from.map((l, i) => (
            <div key={`o${i}`} className="flex bg-diff-del-bg">
              <span className={signCls("del")}>−</span>
              <span className="pr-4 whitespace-pre text-ink">{l || " "}</span>
            </div>
          ))}
          {to.map((l, i) => (
            <div key={`n${i}`} className="flex bg-diff-add-bg">
              <span className={signCls("add")}>+</span>
              <span className="pr-4 whitespace-pre text-ink">{l || " "}</span>
            </div>
          ))}
          {!to.length && <div className="px-3 py-0.5 font-sans text-[11.5px] text-ink-3 italic">{t("extensions-review.suggest_delete")}</div>}
        </div>
      </div>
    </div>
  );
}

function ReviewComment({ c, original }: { c: Comment; original: string[] }) {
  const parts = useMemo(() => splitSuggestions(c.body ?? ""), [c.body]);
  return (
    <div className="flex gap-2.5 px-4 py-2.5">
      <Avatar avatar={c.avatar} name={c.author} size={26} />
      <div className="min-w-0 flex-1">
        <div className="flex min-w-0 items-center gap-2 whitespace-nowrap">
          <span className="truncate text-[12.5px] font-semibold text-ink">{c.author}</span>
          {c.at && <time dateTime={c.at} title={exactTime(c.at)} className="shrink-0 text-[11.5px] text-ink-3 tabular-nums">{ago(c.at)}</time>}
          {c.badge?.text && <Pill tone={PILL[toneOf(c.badge.tone)]}>{c.badge.text}</Pill>}
        </div>
        {c.body && (
          <div className="-mx-4 -mb-2">
            {parts.map((p, i) => (p.kind === "suggestion" ? <Suggestion key={i} from={original} to={p.lines} /> : <ViewMarkdown key={i} text={p.text} compact />))}
          </div>
        )}
      </div>
    </div>
  );
}

/** Inline comments at a line: folded to its first one when resolved; a reply, resolve or reopen. */
export function ThreadCard({ thread, act, busy, original, local }: { thread: Thread; original: string[]; local?: NativeLocal } & Pick<CodeHandlers, "act" | "busy">) {
  const threadLocal = scopeLocal(local, `thread/${thread.id ?? `${thread.side}:${thread.line}`}`);
  const [open, setOpen] = useNativeState(threadLocal, "open", !thread.resolved);
  const [replying, setReplying] = useNativeState(threadLocal, "replying", false);
  const [body, setBody] = useNativeState(threadLocal, "body", "");
  const { id, remove, resolve, reply } = thread;
  const first = thread.comments[0];
  const range = thread.start_line && thread.start_line < thread.line ? `${thread.start_line}–${thread.line}` : "";
  const send = () => {
    if (!body.trim() || !reply) return;
    // kept until it has gone: a reply that failed stays to send again
    whenDone(act(reply, { ...(thread.id ? { thread: thread.id } : {}), body: body.trim() }), () => {
      if (!local) { setBody(""); setReplying(false); }
    });
  };
  return (
    <div
      className={cx("mx-3 my-2 overflow-hidden rounded-control bg-surface font-sans shadow-card sm:max-w-[760px]", thread.pending && "ring-1 ring-orange/40")}
      data-thread={thread.id ?? ""}
      data-unresolved={!thread.resolved && !thread.pending ? "" : undefined}
    >
      <div className="flex items-center border-b border-line">
        <button type="button" onClick={() => setOpen((o) => !o)} aria-expanded={open} className="flex min-w-0 flex-1 items-center gap-2 px-3 py-1.5 text-left text-[11.5px] whitespace-nowrap text-ink-3 transition-colors hover:bg-hover">
          <Chevron open={open} size={10} />
          <span className="min-w-0 flex-1 truncate">
            {range && <span className="mr-1.5 tabular-nums">{t("extensions-review.lines_range", { range })}</span>}
            {open ? t("extensions-codeviews.thread_lines", { count: thread.comments.length }) : `${first?.author ?? ""}: ${first?.body ?? ""}`}
          </span>
          {thread.pending && <Pill tone="orange">{t("extensions-review.draft")}</Pill>}
          {thread.outdated && <Pill tone="orange">{t("extensions-codeviews.outdated")}</Pill>}
          {thread.resolved && <Pill tone="green">{t("extensions-codeviews.resolved")}</Pill>}
        </button>
        {remove && id && (
          <button
            type="button"
            disabled={!!busy}
            onClick={() => act(remove, { thread: id })}
            className="mr-1.5 flex h-6 shrink-0 items-center gap-1 rounded-[6px] px-1.5 text-[11.5px] whitespace-nowrap text-ink-2 transition-colors enabled:hover:bg-hover enabled:hover:text-red disabled:text-ink-3"
          >
            <Icon name="trash" size={11} />
            {t("extensions-review.delete_draft")}
          </button>
        )}
        {resolve && id && (
          <button
            type="button"
            disabled={!!busy}
            onClick={() => act(resolve, { thread: id, resolved: String(!thread.resolved) })}
            className="mr-1.5 flex h-6 shrink-0 items-center gap-1 rounded-[6px] px-1.5 text-[11.5px] whitespace-nowrap text-ink-2 transition-colors enabled:hover:bg-hover disabled:text-ink-3"
          >
            {busy === resolve.id ? <Spinner size={10} /> : <Icon name={thread.resolved ? "undo" : "check"} size={11} />}
            {thread.resolved ? t("extensions-review.reopen") : t("extensions-review.resolve")}
          </button>
        )}
      </div>
      {open && (
        <>
          <div className="divide-y divide-line">
            {thread.comments.map((c, i) => (
              <ReviewComment key={c.id ?? i} c={c} original={original} />
            ))}
          </div>
          {reply && (
            <div className="border-t border-line px-3 py-2.5">
              {replying ? (
                <div className="flex flex-col gap-2">
                  <Box value={body} onChange={setBody} placeholder={t("extensions-codeviews.reply")} autoFocus onSubmit={send} disabled={!!busy && busy !== reply.id} />
                  <div className="flex items-center justify-end gap-2">
                    <Button tone="quiet" onClick={() => setReplying(false)}>
                      {t("extensions-codeviews.cancel")}
                    </Button>
                    <Button tone="primary" busy={busy === reply.id} disabled={!body.trim() || !!busy} onClick={send}>
                      {t("extensions-codeviews.comment")}
                    </Button>
                  </div>
                </div>
              ) : (
                <button type="button" onClick={() => setReplying(true)} className="h-8 w-full rounded-control bg-field px-3 text-left text-[12.5px] text-ink-3 shadow-inset-field transition-colors hover:text-ink-2">
                  {t("extensions-codeviews.reply")}
                </button>
              )}
            </div>
          )}
        </>
      )}
    </div>
  );
}

/**
 * The box for a comment on the lines picked: send it alone (comment) or keep it as a draft of the review (draft; first
 * once a review is under way), or start a suggestion with the lines picked.
 */
export function LineComposer({ pick, body, setBody, path, comment, draft, suggestions, act, busy, original, onCancel, local }: {
  pick: LinePick; body: string; setBody: (b: string) => void; path: string; comment?: UIAction; draft?: UIAction; suggestions?: boolean; original: string[]; onCancel: () => void; local?: NativeLocal;
} & Pick<CodeHandlers, "act" | "busy">) {
  const { drafts } = useReview();
  const values = (b: string) => ({
    path,
    side: pick.side,
    line: String(pick.line),
    ...(pick.start_line ? { start_line: String(pick.start_line) } : {}),
    body: b,
  });
  const go = (a: UIAction | undefined) => {
    if (!a || !body.trim()) return;
    // kept until it has gone: a comment that failed stays to send again
    whenDone(act(a, values(body.trim())), () => {
      if (!local) { onCancel(); setBody(""); }
    });
  };
  const draftFirst = !!draft && drafts > 0;
  const primary = draftFirst ? draft : comment;
  const range = pick.start_line ? `${pick.start_line}–${pick.line}` : String(pick.line);
  return (
    <div className="flex flex-col gap-2">
      <Box value={body} onChange={setBody} autoFocus placeholder={t("extensions-review.comment_on_lines", { range })} onSubmit={() => go(primary)} disabled={!!busy} />
      <div className="flex flex-wrap items-center justify-end gap-2">
        {suggestions && pick.side === "new" && original.length > 0 && (
          <Button tone="quiet" icon="pencil" className="mr-auto" onClick={() => setBody((body ? body.replace(/\n*$/, "\n\n") : "") + suggestionBlock(original))}>
            {t("extensions-review.suggest")}
          </Button>
        )}
        <Button tone="quiet" onClick={onCancel}>
          {t("extensions-codeviews.cancel")}
        </Button>
        {draft && (
          <Button tone={draftFirst ? "primary" : "secondary"} busy={busy === draft.id} disabled={!body.trim() || !!busy} onClick={() => go(draft)}>
            {draftFirst ? t("extensions-review.add_to_review") : t("extensions-review.start_review")}
          </Button>
        )}
        {comment && (
          <Button tone={draftFirst ? "secondary" : "primary"} busy={busy === comment.id} disabled={!body.trim() || !!busy} onClick={() => go(comment)}>
            {draft ? t("extensions-review.comment_now") : t("extensions-codeviews.comment")}
          </Button>
        )}
      </div>
    </div>
  );
}
