// The reasoning effort of a use running on a Chat Completions connection: the levels its model's stored capabilities
// report, and the select the model configuration's editor offers them in.
import { t } from "../../i18n";
import type { ModelProvider } from "../../lib/model-config";
import { EFFORT_LEVELS } from "../../lib/providers";
import { effortTitle } from "../../lib/session-actions";

const inputClass = "h-9 w-full rounded-control bg-field px-3 text-meta text-ink shadow-inset-field outline-none placeholder:text-ink-3 focus:shadow-[inset_0_0_0_1px_var(--accent)] disabled:opacity-60";

/** The model whose capabilities apply: a legacy Chat tier alias resolves to the stored model ID it stands for. */
function capabilityModel(provider: ModelProvider, model: string) {
  const alias = model.trim().toLowerCase().replace(/\[1m\]$/, "");
  const mapped = provider.model_aliases && Object.prototype.hasOwnProperty.call(provider.model_aliases, alias)
    ? provider.model_aliases[alias] : undefined;
  return mapped ?? model;
}

/** The efforts a Chat connection's `model` takes, by the capabilities stored with the connection. */
export function chatEffortState(provider: ModelProvider, model: string) {
  const id = capabilityModel(provider, model);
  const capability = provider.models?.find((item) => item.id === id);
  const exact = !!capability?.all_efforts?.length;
  const reported = exact ? capability?.all_efforts : capability?.efforts;
  // Purpose Save accepts proto.EffortLevels plus off/none. Chat's all_efforts is its exact runtime capability list.
  const reportedEfforts = reported ? [...new Set(reported.flatMap((value) =>
    value === "none" || value === "off" ? ["off"] : EFFORT_LEVELS.includes(value) ? [value] : []))] : reported;
  // Chat reports an empty list as unknown; only no_effort explicitly rules the control out.
  const unsupported = capability?.no_effort === true;
  const unavailable = !unsupported && !!reported?.length && !reportedEfforts?.length;
  // Efforts-only Chat metadata keeps Off as a separate runtime control.
  const reportedOptions = reported?.length && !exact && !reportedEfforts?.includes("off")
    ? ["off", ...(reportedEfforts ?? [])] : reportedEfforts;
  return {
    efforts: unsupported || unavailable ? [] : reported?.length ? reportedOptions ?? [] : ["off", ...EFFORT_LEVELS],
    unsupported, unavailable, reported: !!reported?.length,
  };
}

export function ChatEffortSelect({ state, value, inherited, disabled, onChange }: {
  state: ReturnType<typeof chatEffortState>;
  value: string;
  inherited?: string;
  disabled: boolean;
  onChange: (value: string) => void;
}) {
  const effortLabel = (effort: string) => effort === "off" || effort === "none" ? t("settings-modelconfiguration.api_effort_off") : effortTitle(effort);
  return <label className="block">
    <span className="mb-1 block text-label font-medium text-ink-2">{t("settings-modelconfiguration.effort")}</span>
    <select className={inputClass} value={value} disabled={disabled || (state.unsupported || state.unavailable) && !value} onChange={(event) => onChange(event.target.value)}>
      <option value="">{inherited ? t("settings-modelconfiguration.api_effort_inherit", { effort: effortLabel(inherited) }) : t("settings-modelconfiguration.follow_default")}</option>
      {value && !state.efforts.includes(value) && <option value={value}>{t("settings-modelconfiguration.model_current", { id: effortLabel(value) })}</option>}
      {state.efforts.filter((effort) => value !== "none" || effort !== "off").map((effort) => <option key={effort} value={effort}>{effortLabel(effort)}</option>)}
    </select>
    <span className="mt-1 block text-submeta text-ink-3">{state.unsupported ? t("settings-modelconfiguration.api_effort_unsupported")
      : state.unavailable ? t("settings-modelconfiguration.api_effort_unavailable")
      : state.reported ? t("settings-modelconfiguration.api_effort_hint") : t("settings-modelconfiguration.api_effort_unknown")}</span>
  </label>;
}
