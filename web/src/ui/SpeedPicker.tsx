import { t } from "../i18n";
import { modelSpeeds, speedTitle } from "../lib/model-speed";
import { SpeedIcon } from "./icons/SpeedIcon";
import { FloatingSegment } from "./UnderlineTabs";

interface SpeedProps {
  value?: string;
  disabled?: boolean;
  onReselect?: (speed: string) => void;
  onChange: (speed: string) => void;
}

export function SpeedSegments({ speeds, value, disabled, onChange, onReselect }: SpeedProps & { speeds: string[] }) {
  return (
    <fieldset disabled={disabled} className="flex min-w-0">
      <FloatingSegment size="md" ariaLabel={t("ui-modelpanel.speed")} value={value || ""} onChange={onChange} onReselect={onReselect}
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

/** Only settings can clear a speed override. Chats show the effective native speed. */
export function SpeedPicker({ speeds, inherited, allowInherit = true, ...props }: SpeedProps & { speeds?: string[]; inherited?: string; allowInherit?: boolean }) {
  const choices = modelSpeeds.filter((speed) => speeds?.includes(speed));
  if (choices.length < 2) return null;
  const auto = inherited && speeds?.includes(inherited) ? inherited : undefined;
  const active = props.value || auto;
  return (
    <div className="flex min-w-0 flex-wrap items-center justify-between gap-2" data-speed-picker>
      <div className="min-w-0 text-label font-medium text-ink">
        {t("ui-modelpanel.speed")}
        {!props.value && auto && <span className="ml-1.5 font-normal text-ink-2">{speedTitle(auto)}</span>}
      </div>
      <SpeedSegments {...props} onReselect={props.onReselect ?? (allowInherit ? undefined : props.onChange)} speeds={allowInherit ? ["", ...choices] : choices} />
      {(active === "fast" || active === "ultrafast") && <span className="w-full text-submeta text-ink-2">{t("ui-modelpanel.speed_cost")}</span>}
    </div>
  );
}
