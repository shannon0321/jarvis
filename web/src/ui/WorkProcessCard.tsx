import { createContext, useContext, useState, type ReactNode } from "react";
import { t } from "../i18n";
import { transcriptPreview } from "../lib/transcript-prose";
import { Collapse, cx } from "./atoms";
import { Chevron } from "./icons/IconTurn";
import { CHEVRON_ON_HOVER, CHEVRON_SLOT, CHEVRON_STEP, ROW_CHROME, ROW_HOVER, STATUS_SLOT } from "./work-row";

/** On a shared screen, a process title can itself be the first sentence of a private prompt. */
export const ConcealWorkPreviews = createContext(false);

interface WorkProcessCardProps {
  lead: ReactNode;
  /** What was done, before whom or what it was about. */
  badge?: string;
  badgeData?: Record<string, string | undefined>;
  title: string;
  /** At its end, only what is out of the ordinary. */
  status?: ReactNode;
  /** What was sent. It is read where it went; one that went nowhere opens in place to it. */
  preview?: string;
  /** What did not go as meant, in the open under it. */
  detail?: ReactNode;
  /** Where it leads. */
  onClick?: () => void;
  tooltip?: string;
  ariaLabel?: string;
  data?: Record<string, string | undefined>;
}

function rowText(text: string) {
  return transcriptPreview(text).replace(/<\/?persona-[\w-]+\b[^>]*>/g, "").trim();
}

const BUTTON = "block w-full min-w-0 rounded-[8px] text-left focus-ring-inset";

/** A tool's receipt on the work rail: a row as the calls around it are (work-row.ts). */
export function WorkProcessCard({ lead, title, badge, badgeData, status, preview, detail, onClick, tooltip, ariaLabel, data }: WorkProcessCardProps) {
  const [open, setOpen] = useState(false);
  const conceal = useContext(ConcealWorkPreviews);
  const text = rowText(preview ?? ""), name = conceal && badge ? badge : rowText(title);
  const opens = !onClick && Boolean(text || conceal && detail);
  const whole = { ...data, "data-work-process-card": "" };
  const line = (
    <span className={cx(ROW_CHROME, "items-center", conceal && "min-h-11! px-0")}>
      <span aria-hidden data-work-process-icon className={STATUS_SLOT}>{lead}</span>
      <span className="min-w-0 truncate text-[length:var(--chat-secondary)] text-tool-ink transition-colors duration-150 group-hover:text-ink motion-reduce:transition-none">
        {!conceal && badge && <><span {...badgeData} data-work-process-badge>{badge}</span>{" · "}</>}<span data-work-process-title>{name}</span>
      </span>
      {(opens || onClick) && <span aria-hidden className={cx(CHEVRON_SLOT, !opens && CHEVRON_STEP, !open && CHEVRON_ON_HOVER)}>
        <Chevron open={open} from={opens ? "down" : "right"} size={13} />
      </span>}
      {status && <span className="ml-auto flex min-w-0 shrink-0 items-center pl-2 text-label text-tool-ink">{status}</span>}
    </span>
  );
  const wrong = detail && <span data-work-process-detail className={cx("block pb-1 text-label leading-[1.45] text-ink-2 [overflow-wrap:anywhere]", !conceal && "pl-8")}>{detail}</span>;
  if (onClick) {
    const jump = <button {...whole} type="button" onClick={onClick} aria-label={conceal ? undefined : ariaLabel}
      title={conceal ? undefined : [tooltip ?? name, text].filter(Boolean).join("\n")} className={cx(BUTTON, ROW_HOVER)}>{line}{!conceal && wrong}</button>;
    if (!conceal || !wrong) return jump;
    return (
      <div className="min-w-0">
        <div className="flex items-center">
          {jump}
          <button type="button" aria-label={t("lib-work-groups.work")} aria-expanded={open} onClick={() => setOpen(!open)}
            className="flex size-11 shrink-0 items-center justify-center rounded-control text-tool-ink hover:text-ink">
            <Chevron open={open} from="down" size={13} />
          </button>
        </div>
        <Collapse open={open} lazy>{wrong}</Collapse>
      </div>
    );
  }
  return (
    <div {...whole} className="min-w-0">
      {opens ? <button type="button" onClick={() => setOpen(!open)} aria-expanded={open} className={cx(BUTTON, ROW_HOVER)}>{line}</button> : line}
      {!conceal && wrong}
      {opens && <Collapse open={open} lazy>
        {conceal && wrong}
        <div data-work-process-preview className={cx("pb-2 leading-[1.7] whitespace-pre-line text-ink-2 select-text [overflow-wrap:anywhere]", conceal ? "text-[length:var(--chat-secondary)]" : "pl-8 text-meta")}>{text}</div>
      </Collapse>}
    </div>
  );
}
