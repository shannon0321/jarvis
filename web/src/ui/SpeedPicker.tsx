import { t } from "../i18n";
import { SpeedIcon } from "./icons/SpeedIcon";
import { FloatingSegment } from "./UnderlineTabs";

export function speedTitle(speed: string) {
  if (!speed) return t("ui-modelpanel.speed_default");
  if (speed === "fast") return t("ui-modelpanel.fast_short");
  if (speed === "ultrafast") return t("ui-modelpanel.speed_ultra");
  return t("ui-modelpanel.speed_standard");
}

interface SpeedProps {
  value?: string;
  disabled?: boolean;
  onChange: (speed: string) => void;
}

export function SpeedSegments({ speeds, value, disabled, onChange }: SpeedProps & { speeds: string[] }) {
  return (
    <fieldset disabled={disabled} className="flex min-w-0">
      <FloatingSegment size="md" ariaLabel={t("ui-modelpanel.speed")} value={value || ""} onChange={onChange}
        className="max-w-full flex-wrap"
        items={speeds.map((speed) => ({
          key: speed,
          dataAttrs: { "data-panel-speed": speed || "auto" },
          label: speed === "fast" ? <span className="inline-flex items-center gap-1" title={t("ui-modelpanel.fast")}><SpeedIcon />{speedTitle(speed)}</span> : speedTitle(speed),
          ariaLabel: speedTitle(speed),
        }))} />
    </fieldset>
  );
}

/** New starts have an Auto choice. A running thread has only its native speeds. */
export function SpeedPicker({ speeds, inherited, ...props }: SpeedProps & { speeds?: string[]; inherited?: string }) {
  const choices: string[] | undefined = speeds?.filter((s) => s === "standard" || s === "fast" || s === "ultrafast");
  if (!choices || choices.length < 2) return null;
  const auto = inherited && choices.includes(inherited) ? inherited : undefined;
  const active = props.value || auto;
  return (
    <div className="flex min-w-0 flex-wrap items-center justify-between gap-2" data-speed-picker>
      <div className="min-w-0 text-label font-medium text-ink">
        {t("ui-modelpanel.speed")}
        {!props.value && auto && <span className="ml-1.5 font-normal text-ink-2">{speedTitle(auto)}</span>}
      </div>
      <SpeedSegments {...props} speeds={["", ...choices]} />
      {(active === "fast" || active === "ultrafast") && <span className="w-full text-submeta text-ink-2">{t("ui-modelpanel.speed_cost")}</span>}
    </div>
  );
}
