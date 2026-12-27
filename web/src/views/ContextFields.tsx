import { useId } from "react";
import { formatNumber, t } from "../i18n";
import { contextField, contextFields, type ContextDraft, type ContextOptions } from "../lib/context-policy";
import { cx } from "../ui/atoms";

export function ContextFields({ draft, options, onChange }: {
  draft: ContextDraft;
  options: ContextOptions;
  onChange: (next: ContextDraft) => void;
}) {
  const id = useId();
  const input = "focus-ring min-h-11 w-full min-w-0 rounded-control bg-inset px-2.5 text-reading tabular-nums text-ink placeholder:text-ink-2";
  return (
    <div className="@container/fields" data-context-fields>
      <div className="grid min-w-0 gap-3 @min-[34rem]/fields:grid-cols-2">
        {contextFields.map((key) => {
          const { value, label, inherited, choices, source, hint, editable, valid } = contextField(key, options, draft[key]);
          const set = (next: string) => onChange({ ...draft, [key]: next });
          const field = id + key;
          const placeholder = inherited != null ? formatNumber(inherited) : t("context-policy.native");
          return (
            <div key={key}>
              <div className="flex items-baseline justify-between gap-2 text-label">
                <label htmlFor={field} className="font-medium text-ink">{label}</label>
                <span className="text-ink-2">{source}</span>
              </div>
              <div className="mt-1 flex min-w-0 items-center gap-2">
                {editable && choices?.length ? (
                  <select id={field} className={input} value={value} aria-invalid={!valid} aria-describedby={field + "-hint"} onChange={(e) => set(e.target.value)}>
                    <option value="">{placeholder}</option>
                    {value && !valid && <option value={value}>{value}</option>}
                    {choices.map((n) => <option key={n} value={n}>{formatNumber(n)}</option>)}
                  </select>
                ) : (
                  <input id={field} type="text" inputMode="numeric" autoComplete="off" readOnly={!editable} aria-invalid={!valid} aria-describedby={field + "-hint"}
                    className={cx(input, !editable && "bg-transparent px-0")} value={value} placeholder={placeholder} onChange={(e) => set(e.target.value)} />
                )}
                {value && <button type="button" className="min-h-11 min-w-11 shrink-0 rounded-control px-1 text-label whitespace-nowrap text-ink-2 hover:bg-hover"
                  aria-label={t("context-policy.reset_field", { field: label })} onClick={() => { set(""); document.getElementById(field)?.focus(); }}>{t("context-policy.reset")}</button>}
              </div>
              <p id={field + "-hint"} className={cx("mt-1 text-submeta tabular-nums", valid ? "text-ink-2" : "text-red")}>{hint}</p>
            </div>
          );
        })}
      </div>
    </div>
  );
}
