// New agent's permission mode: the last value of the row under the first message box (chat/mode-chip.tsx),
// with what the Agent starts in: the modes its launcher lists (lib/session-actions.ts startModes), after "Follow the
// launcher", which sends none, where the launcher names no mode of its own (#8261). What each mode does is its row's
// tooltip; Full access is also said in red under the box (NewAgent.tsx).
import { pickerIcon } from "../lib/header-mode";
import { BYPASS_MODE, BYPASS_WARNING, type startModes } from "../lib/session-actions";
import { Menu, useMenu } from "../ui/atoms";
import { t } from "../i18n";
import { LISTED_DEFAULT_ICON, ModeValue } from "./chat/mode-chip";

export function NewAgentMode({ value, modes, onChange }: {
  /** The mode it starts in; "": the launcher's own. */
  value: string;
  modes: ReturnType<typeof startModes>;
  onChange: (mode: string) => void;
}) {
  const menu = useMenu();
  const current = modes.options.find((o) => o.id === value);
  const hint = t("newagent.provider_mode_hint");
  const label = current?.title ?? t("newagent.follow_launcher");
  const tip = !current ? hint : current.id === BYPASS_MODE ? BYPASS_WARNING : current.detail;
  return (
    <>
      <ModeValue
        data-testid="new-agent-mode"
        mode={current?.id} icon={current ? pickerIcon(current.id) : LISTED_DEFAULT_ICON} words={label} tip={tip}
        label={t("newagent.permission_mode_named", { mode: label })}
        open={Boolean(menu.anchor)} onOpen={menu.open}
      />
      {menu.anchor && (
        <Menu
          anchor={menu.anchor}
          onClose={menu.close}
          side="top"
          align="right"
          width={300}
          items={[
            ...(modes.initial ? [] : [{ key: "launcher", label: t("newagent.follow_launcher"), icon: LISTED_DEFAULT_ICON, radio: true, checked: !current, tip: hint, onSelect: () => onChange("") }]),
            ...modes.options.map((o) => ({
              key: o.id,
              label: o.title,
              icon: pickerIcon(o.id),
              radio: true,
              checked: o.id === current?.id,
              tip: o.id === BYPASS_MODE ? BYPASS_WARNING : o.detail,
              danger: o.id === BYPASS_MODE,
              divider: o.id === BYPASS_MODE,
              onSelect: () => onChange(o.id),
            })),
          ]}
        />
      )}
    </>
  );
}
