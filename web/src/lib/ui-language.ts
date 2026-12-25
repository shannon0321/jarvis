// The interface language as an account setting (feature `ui_language_v1`, AGENTS/protocol/i18n.md): a browser that
// follows the account shows the hub's user language (`locale` of the hello and of the `locale` event) and switches to it
// with the reload lib/language-sync.ts waits for; one set to "this device only" (lib/ui-prefs.ts) keeps its own choice,
// Match system included. Each client_hello says which it is (`locale_scope`), so neither moves the user's language by
// what it shows. Picking a language while following the account changes it for every device: the hello says it
// (`user_locale`) until the hub's own says it back.
import { languagePreference, LANGS, setLanguagePreference, storeLanguagePreference } from "../i18n";
import { removeStoredValue, storedValue, storeValue } from "./compatibility";
import { deviceOnly } from "./ui-prefs";

// The language picked here for every device, until the hub says it is the user's.
const CHOSEN_KEY = "persona.language.chosen";

function chosen(): string | null {
  try {
    const v = storedValue(CHOSEN_KEY);
    return v && LANGS.includes(v) ? v : null;
  } catch {
    return null;
  }
}

export function followsAccount(): boolean {
  return !deviceOnly();
}

/** What client_hello says of its language beyond `locale` (an older hub reads neither). */
export function helloLanguage(): { locale_scope: "account" | "device"; user_locale?: string } {
  if (deviceOnly()) return { locale_scope: "device" };
  const lang = chosen();
  return lang ? { locale_scope: "account", user_locale: lang } : { locale_scope: "account" };
}

/**
 * The hub's user language `locale` as this browser takes it: the language it now keeps (the page then reloads into it
 * when it may), or null when there is nothing to change. A language picked here waits until the hub says it back.
 */
export function takeAccountLanguage(locale: unknown): string | null {
  if (!followsAccount() || typeof locale !== "string" || !LANGS.includes(locale)) return null;
  const lang = chosen();
  if (lang) {
    if (lang === locale) {
      try {
        removeStoredValue(CHOSEN_KEY);
      } catch {
        // kept: the next hello says it again, which changes nothing
      }
    }
    return null;
  }
  if (locale === languagePreference()) return null;
  storeLanguagePreference(locale);
  return locale;
}

/** Settings › Language while following the account: the user's language for every device. `sayHello` tells the hub on
 *  the open socket; the page then reloads into it, and its next hello says it again until the hub has it. */
export function chooseAccountLanguage(lang: string, sayHello: () => void) {
  try {
    storeValue(CHOSEN_KEY, lang);
  } catch {
    // not kept: this socket's hello still says it
  }
  sayHello();
  setLanguagePreference(lang);
}
