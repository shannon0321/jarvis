// Settings › General › Appearance › This device only: this browser keeps its own theme, language and display choices
// instead of the account's (lib/ui-prefs.ts). The hub hears the language scope at once (client_hello.locale_scope).
import { sayHello } from "../../lib/store";
import { setDeviceOnly, useDeviceOnly } from "../../lib/ui-prefs";
import { t } from "../../i18n";
import { Row, Switch } from "./SettingsParts";

export function DeviceOnlyRow() {
  const on = useDeviceOnly();
  return (
    <Row label={t("ui-prefs.device_only")} hint={t("ui-prefs.device_only_hint")} wrapHint anchor="device-only">
      <Switch
        on={on}
        onChange={(next) => {
          setDeviceOnly(next);
          sayHello();
        }}
        label={t("ui-prefs.device_only")}
      />
    </Row>
  );
}
