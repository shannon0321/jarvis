// Settings › General › Appearance › Language (AGENTS/protocol/i18n.md): Match system, or one of the two languages, each by
// its own name. While this browser follows the account (feature ui_language_v1, lib/ui-language.ts) it is the account's
// language, one of the languages, and a pick changes it on every device; "This device only" (DeviceOnlyRow) brings back
// this browser's own choice.
import { Select } from "../../ui/Select";
import { useState } from "react";
import { currentLanguage, LANG_NAMES, LANGS, languagePreference, setLanguagePreference, systemLanguage, t, type LangPreference } from "../../i18n";
import { sayHello } from "../../lib/store";
import { chooseAccountLanguage } from "../../lib/ui-language";
import { useDeviceOnly } from "../../lib/ui-prefs";
import { Row } from "./SettingsParts";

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
      <Select value={account ? currentLanguage() : pref} onChange={(v) => choose(v as LangPreference)} aria-label={t("language.label")}
        className="min-w-36 max-sm:w-full" options={[
          ...(!account ? [{ value: "system", label: t("language.system_detail", { language: LANG_NAMES[systemLanguage()] }) }] : []),
          ...LANGS.map((lang) => ({ value: lang, label: LANG_NAMES[lang], lang })),
        ]} />
    </Row>
  );
}
