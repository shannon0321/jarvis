// Settings › Models, second half: what can be used and how much is left. One card for one account, whatever number of
// computers and commands sign in with it. Pressed, it opens in place: its short line of bars becomes the whole quota.
import { type ReactNode, useId } from "react";
import { t } from "../../../i18n";
import type { ModelAccount, QuotaLine, Trouble } from "../../../lib/model-accounts";
import { isCritical, isWarn } from "../../../lib/usage-windows";
import { Collapse, cx } from "../../../ui/atoms";
import { Chevron } from "../../../ui/icons/IconTurn";
import { Meter } from "../../UsageBars";
import { Mark } from "./Uses";

/** How many models a shut card names. */
export const NAMED = 3;

export function AccountRow({ account: a, models, quota, note, trouble, action, open, onToggle, children }: {
  account: Pick<ModelAccount, "name" | "engine" | "engineLabel">;
  /** The models by name. */
  models: string[];
  quota: QuotaLine[];
  /** What is said in place of a quota. */
  note: string;
  trouble?: Trouble;
  /** What can be done about the trouble, on the card. */
  action?: ReactNode;
  open: boolean;
  onToggle: () => void;
  children: ReactNode;
}) {
  const panel = useId();
  const short = quota.filter((q) => !q.model).slice(0, 2);
  return (
    <div data-model-account={a.name} className="relative scroll-mt-4">
      <button type="button" aria-expanded={open} aria-controls={panel} onClick={onToggle}
        className={cx("block w-full py-3 pr-4 pl-10 text-left transition-colors duration-(--dur-touch) focus-ring-inset", !open && "hover:bg-hover")}>
        <span className="relative flex min-w-0 items-baseline gap-x-3 pr-7 max-sm:flex-col max-sm:gap-y-1">
          <span className="absolute top-0.5 -left-6 flex"><Mark engine={a.engine} label={a.engineLabel} /></span>
          <span className="min-w-0 truncate text-meta font-medium text-ink max-sm:max-w-full sm:min-w-24 sm:max-w-1/2 sm:shrink-0">{a.name}</span>
          <span className={cx("min-w-0 truncate text-label max-sm:min-h-[1lh] max-sm:max-w-full", trouble ? "text-red" : "text-ink-3", action !== undefined && "sm:pr-20")}>
            {trouble?.text ?? <>{models.slice(0, NAMED).join(t("settings-models.comma"))}{models.length > NAMED && <span className="max-sm:hidden">{t("settings-models.models_more", { count: models.length - NAMED })}</span>}</>}
          </span>
          <span className="absolute top-1 right-0 flex text-ink-3"><Chevron open={open} from="down" size={12} /></span>
        </span>
        {(short.length > 0 || note) && (
          <Collapse open={!open || !short.length}>
            <span className="grid gap-x-8 gap-y-1 pt-1.5 sm:grid-cols-[minmax(0,1.45fr)_minmax(0,1fr)]">
              {/* when the first one is back is always said, the other's only when it matters; one that is used up says it above */}
              {short.length ? short.map((q, i) => <Quota key={q.name} account={a.name} line={trouble && q.used >= 100 || i && !isWarn(q.used) ? { ...q, back: undefined } : q} />) : <span className="text-label text-ink-3">{note}</span>}
            </span>
          </Collapse>
        )}
      </button>
      {action && <span className="absolute top-2 right-10">{action}</span>}
      <Collapse open={open} lazy>
        <div id={panel} className={cx("flex flex-col gap-4 pr-4 pb-4 pl-10", short.length > 0 && "-mt-3")}>
          {short.length > 0 && <div className="flex flex-col gap-1.5 pt-1.5">{quota.map((q) => <Quota key={q.name + (q.model ?? "")} account={a.name} line={q} wide />)}</div>}
          {children}
        </div>
      </Collapse>
    </div>
  );
}

/** A window of the account, with the numbers and colours of the left column's foot. `wide`: a line of its own. */
function Quota({ account, line: q, wide }: { account: string; line: QuotaLine; wide?: boolean }) {
  const percent = `${Math.round(q.used)}%`, name = q.model ? t("settings-models.window_of_model", { window: q.name, model: q.model }) : q.name;
  return (
    <span className={cx("flex min-w-0 items-center gap-2 text-label", wide && "max-sm:flex-wrap max-sm:gap-y-1.5")}>
      <span className={cx("shrink-0 truncate text-ink-3", wide ? "w-24 max-sm:flex-1" : "min-w-14 max-w-20")}>{name}</span>
      <span className={cx("min-w-8 flex-1", wide && "max-sm:order-last max-sm:basis-full")}><Meter used={q.used} label={t("settings-models.window_used", { account, window: name, percent })} /></span>
      <span className={cx("shrink-0 font-medium tabular-nums", wide && "w-9 text-right", isCritical(q.used) ? "text-red" : isWarn(q.used) ? "text-attention" : "text-green")}>{percent}</span>
      {(q.back || wide) && <span className={cx("shrink-0 text-ink-3 tabular-nums", wide && "sm:w-28")}>{q.back && t("settings-models.resets_at", { time: q.back })}</span>}
    </span>
  );
}
