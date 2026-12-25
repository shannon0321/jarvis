// Settings › Models, first half: who works with which model. A use stands at the left, what it runs on beside it, and under
// that what it is for, in words a person has: no launcher, no id. Agents have a line for each setup they run on, with the
// kinds of work behind it (lib/model-uses.ts), not one for each name the main chat dispatches by.
import { useRef, type ReactNode, type Ref } from "react";
import { t } from "../../../i18n";
import type { ShownSetup } from "../../../lib/model-uses";
import { effortTitle } from "../../../lib/session-actions";
import { Button } from "../../../ui/atoms";
import { Icon } from "../../../ui/icons";
import { ProviderMark } from "../../../ui/model-panel/ProviderMark";

/** A maker's logo; two arrows for a gateway or a key, which is no maker's. */
export function Mark({ engine, label }: { engine: string; label?: string }) {
  return engine ? <ProviderMark engine={engine} label={label} size={16} /> : <Icon name="arrowLeftRight" size={16} className="shrink-0 text-ink-2" />;
}

export function Use({ name, children }: { name: string; children: ReactNode }) {
  return (
    <div data-model-use={name} className="px-4 py-3 sm:grid sm:grid-cols-[7.5rem_minmax(0,1fr)] sm:gap-x-4">
      <h3 className="text-meta font-medium text-ink max-sm:mb-2">{name}</h3>
      <div className="flex min-w-0 flex-col gap-3">{children}</div>
    </div>
  );
}

/** One setup: whose it is, the model by its name and the level, what it does under it, and the way to another one. */
export function Runs({ setup, about, name, children, onChange, changeRef }: {
  setup: ShownSetup;
  about: ReactNode;
  /** Whose model "Change" changes, for a screen reader. */
  name: string;
  /** What is wrong with it or still to be proved, under what it does. */
  children?: ReactNode;
  onChange?: (anchor: HTMLButtonElement) => void;
  changeRef?: Ref<HTMLButtonElement>;
}) {
  const own = useRef<HTMLButtonElement | null>(null);
  const button = (el: HTMLButtonElement | null) => {
    own.current = el;
    if (typeof changeRef === "function") changeRef(el);
    else if (changeRef) changeRef.current = el;
  };
  return (
    <div className="flex min-w-0 items-start gap-3">
      <div className="min-w-0 flex-1">
        <div className="flex min-w-0 items-center gap-2 text-meta">
          {setup.unset ? <span className="w-4 shrink-0" /> : <Mark engine={setup.engine} label={setup.engineLabel} />}
          <span className="min-w-0 truncate text-ink">
            <span className={setup.unset ? "text-ink-3" : "font-medium"}>{setup.model}</span>
            {setup.effort && <span className="text-ink-2"> · {effortTitle(setup.effort)}</span>}
            {setup.via && <span className="text-ink-3"> · {setup.via}</span>}
          </span>
        </div>
        <p className="mt-1 pl-6 text-label leading-[1.5] text-ink-3">{about}</p>
        {children && <div className="mt-1 pl-6 text-label leading-[1.5] empty:hidden">{children}</div>}
      </div>
      {onChange && (
        <span className="-my-1 -mr-2 shrink-0">
          <Button ref={button} tone="quiet" size="sm" aria-label={t("settings-models.change_label", { name })} onClick={() => own.current && onChange(own.current)}>{t("settings-models.change")}</Button>
        </span>
      )}
    </div>
  );
}
