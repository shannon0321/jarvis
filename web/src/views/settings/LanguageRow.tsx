// Settings › General › Appearance › Language (AGENTS/protocol/i18n.md): Match system, or one of the two languages, each by
// its own name. While this browser follows the account (feature ui_language_v1, lib/ui-language.ts) it is the account's
// language, one of the languages, and a pick changes it on every device; "This device only" (DeviceOnlyRow) brings back
// this browser's own choice.
import { useState } from "react";
import { currentLanguage, LANG_NAMES, LANGS, languagePreference, setLanguagePreference, systemLanguage, t, type LangPreference } from "../../i18n";
import { sayHello } from "../../lib/store";
import { chooseAccountLanguage } from "../../lib/ui-language";
import { useDeviceOnly } from "../../lib/ui-prefs";
import { cx } from "../../ui/atoms";
import { Row } from "./SettingsParts";

const controlClass = "h-8 rounded-control bg-field px-2.5 text-[12.5px] text-ink shadow-inset-field outline-none focus:shadow-[inset_0_0_0_1px_var(--accent)] pointer-coarse:min-h-11";

export function LanguageRow() {
  const [pref, setPref] = useState<LangPreference>(languagePreference);
  const own = useDeviceOnly();
  const account = !own;
  const choose = (p: LangPreference) => {
    setPref(p);
    if (account) chooseAccountLanguage(p, sayHello);
    else setLanguagePreference(p);
  };
  return (
    <Row label={t("language.label")} hint={account ? t("ui-prefs.language_hint") : t("language.hint")} wrapHint stackOnNarrow anchor="language">
      {/* on a phone under its sentence, the width of the row */}
      <select value={account ? currentLanguage() : pref} onChange={(e) => choose(e.target.value as LangPreference)} className={cx(controlClass, "min-w-[140px] max-sm:w-full")} aria-label={t("language.label")}>
        {!account && <option value="system">{t("language.system_detail", { language: LANG_NAMES[systemLanguage()] })}</option>}
        {LANGS.map((l) => (
          <option key={l} value={l} lang={l}>
            {LANG_NAMES[l]}
          </option>
        ))}
      </select>
    </Row>
  );
}
