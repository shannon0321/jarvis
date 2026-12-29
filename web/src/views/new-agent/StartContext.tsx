import { useState } from "react";
import { formatNumber, t } from "../../i18n";
import { contextField, contextFields } from "../../lib/context-policy";
import { Collapse } from "../../ui/atoms";
import { Chevron } from "../../ui/icons/IconTurn";
import { ContextFields } from "../ContextFields";
import type { useStartContext } from "./use-start-context";

export function StartContext({ context }: { context: ReturnType<typeof useStartContext> }) {
  const { draft, options, setDraft, problem } = context;
  const [open, setOpen] = useState(Boolean(problem));
  const [window, compact] = contextFields.map((key) => {
    const field = contextField(key, options, draft);
    const value = field.value ? Number(field.value) : field.inherited;
    return !field.valid ? t("context-policy.check") : value ? formatNumber(value) : t("context-policy.native");
  });
  return (
    <div className="border-b border-line text-label">
      <button type="button" data-start-context aria-expanded={open} className="flex h-8 pointer-coarse:min-h-11 w-full items-center justify-between gap-2 px-3.5 text-left text-ink-2 focus-ring-inset hover:bg-hover" onClick={() => setOpen(!open)}>
        <span className="min-w-0 truncate tabular-nums">{t("context-policy.summary", { window, compact })}</span>
        <Chevron open={open} size={12} />
      </button>
      <Collapse open={open} lazy>
        <div className="max-h-[min(40dvh,max(6rem,var(--kb-h)-16rem))] overflow-y-auto overscroll-contain px-3.5 pt-1 pb-3 scroll-p-ring">
          <ContextFields draft={draft} options={options} onChange={setDraft} />
          <p className="mt-2 text-submeta text-ink-2">{t("context-policy.once")}</p>
          {problem && <p role="alert" className="mt-1 text-label text-red">{problem}</p>}
        </div>
      </Collapse>
    </div>
  );
}
