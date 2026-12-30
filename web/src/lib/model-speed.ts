import { t } from "../i18n";

const tiersBySpeed = { standard: "default", fast: "priority", ultrafast: "ultrafast" } as const;
export type ModelSpeed = keyof typeof tiersBySpeed;
export const modelSpeeds = Object.keys(tiersBySpeed) as ModelSpeed[];

export function startSpeedOptions(speeds?: readonly string[]): ModelSpeed[] {
  return modelSpeeds.filter((speed) => speeds?.includes(speed));
}

export function modelSpeed(value?: string): ModelSpeed | undefined {
  return modelSpeeds.find((speed) => speed === value);
}

/** An omitted speed inherits the CLI setting, which the catalog may not know. */
export function startSpeedValue(speeds: readonly string[] | undefined, value?: string): ModelSpeed | undefined {
  const speed = modelSpeed(value);
  return speed && speeds?.includes(speed) ? speed : undefined;
}

export function serviceTierForSpeed(speed: ModelSpeed): string {
  return tiersBySpeed[speed];
}

export function speedForServiceTier(tier?: string): ModelSpeed | undefined {
  return modelSpeeds.find((speed) => tiersBySpeed[speed] === tier);
}

export function advertisedSpeeds(tiers?: readonly { id: string }[]): ModelSpeed[] {
  return modelSpeeds.filter((speed) => tiers?.length && (speed === "standard" || tiers.some(({ id }) => id === tiersBySpeed[speed])));
}

export function speedTitle(speed: string) {
  if (!speed || speed === "auto") return t("ui-modelpanel.speed_default");
  if (speed === "fast") return t("ui-modelpanel.fast_short");
  if (speed === "ultrafast") return t("ui-modelpanel.speed_ultra");
  return t("ui-modelpanel.speed_standard");
}
