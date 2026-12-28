// Where Settings is: which category the URL opens, and the list of them a phone shows first. Wide, the categories are in
// the left sidebar and /settings is "General"; phone width, /settings is the list (as on iOS), a category is
// /settings?tab=… pushed over it, and Back goes back to the list. A link to a category that no longer exists opens the
// Settings root.
import { t } from "../../i18n";
import type { IconName } from "../../ui/icons";
import { SUB, type SettingsSection, type Tab } from "../../lib/settings-href";

// Links from before the categories were combined keep their extra provider parameters. A fragment is the legacy
// category's destination within its new page, so a shared link still lands on the same section.
const LEGACY_TABS: Record<string, { tab: Tab; section: SettingsSection | null }> = {
  "model-config": { tab: "models", section: "model-config" },
};

// `hint`: one short line under the category on the phone's list, so what it holds is clear without opening it.
export const TAB_INFO: Record<Tab, { label: string; icon: IconName; hint: string }> = {
  general: { label: t("settings-nav.tab_general"), icon: "gear", hint: t("settings-nav.hint_general") },
  notifications: { label: t("settings-nav.tab_notifications"), icon: "bell", hint: t("settings-nav.hint_notifications") },
  models: { label: t("settings-nav.tab_models"), icon: "layers", hint: t("settings-nav.hint_models") },
  devices: { label: t("settings-nav.tab_devices"), icon: "key", hint: t("settings-nav.hint_devices") },
  names: { label: t("settings-nav.tab_names"), icon: "person", hint: t("settings-nav.hint_names") },
  rules: { label: t("settings-nav.tab_rules"), icon: "bookmark", hint: t("settings-nav.hint_rules") },
  wiring: { label: t("settings-nav.tab_wiring"), icon: "sliders", hint: t("settings-nav.hint_wiring") },
  connections: { label: t("settings-nav.tab_connections"), icon: "link", hint: t("settings-nav.hint_connections") },
};

/** The hello's feature of a server that serves Capabilities (settings/wiring); one from before it has no such page. */
export const WIRING_FEATURE = "settings_wiring_v1";

/** Every category, in the order shown. */
export const TABS = Object.keys(TAB_INFO) as Tab[];

/** The categories in the two groups that the wide list and the phone's first page show them in. */
export const TAB_GROUPS: { label: string; tabs: Tab[] }[] = [
  { label: t("settings-nav.group_basic"), tabs: ["general", "notifications", "models", "devices"] },
  { label: t("settings-nav.group_yours"), tabs: ["names", "rules", "wiring", "connections"] },
];

/** The current assistant's pages: they read and write that assistant only (its names, its model providers and configuration), and
 *  an item opened in one goes back to its list when the pick changes. */
export const ASSISTANT_TABS: ReadonlySet<Tab> = new Set<Tab>(["names", "models", "wiring", "connections"]);

/** The category and item a URL's query names; `tab` is null when it names none (the phone's list). */
export function settingsAt(search: string, hash = ""): { tab: Tab | null; sub: string | null; section: SettingsSection | null } {
  const q = new URLSearchParams(search);
  const old = q.get("tab");
  const legacy = old ? LEGACY_TABS[old] : undefined;
  const t = (legacy?.tab ?? old) as Tab;
  if (!TABS.includes(t)) return { tab: null, sub: null, section: sectionOfHash(hash, "general") };
  const param = SUB[t];
  const sub = param ? q.get(param) : null;
  const section = legacy?.section ?? sectionOfHash(hash, t);
  return { tab: t, sub, section };
}

/** Replace a legacy Settings URL in place, retaining provider parameters: a category that was combined into another, and
 *  the owner's rules, which were a section of General before they had a page. */
export function redirectLegacySettings(search: string, hash: string): string | null {
  const q = new URLSearchParams(search);
  const old = q.get("tab");
  if (hash === "#settings-rules" && (!old || old === "general")) {
    q.set("tab", "rules");
    return `/settings?${q.toString()}`;
  }
  if (!old || !LEGACY_TABS[old]) return null;
  const at = settingsAt(q.toString(), hash);
  if (!at.tab) return null;
  q.set("tab", at.tab);
  return `/settings?${q.toString()}${at.section ? `#settings-${at.section}` : ""}`;
}

function sectionOfHash(hash: string, tab: Tab): SettingsSection | null {
  const section = hash.startsWith("#settings-") ? hash.slice("#settings-".length) : "";
  if (tab === "models" && (section === "providers" || section === "model-config")) return section;
  return null;
}
