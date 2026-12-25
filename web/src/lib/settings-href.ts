// Settings URLs can be built without loading the category list.
export const TABS = ["general", "notifications", "models", "connections", "devices"] as const;
export type Tab = (typeof TABS)[number];
export type SettingsSection = "providers" | "model-config" | "rules";

// The tab whose page opens one of its items, and the query parameter that names it.
export const SUB: Partial<Record<Tab, string>> = { models: "purpose", connections: "connection" };

/** The URL of a category (and its open item). "General" is plain /settings on a wide screen, where that opens it; on a
 *  phone /settings is the list, so it is named. */
export function settingsHref(tab: Tab, id: string | null, phone: boolean, manager?: string | null, section?: SettingsSection | null): string {
  const param = SUB[tab];
  const query = `/settings?tab=${tab}${id && param ? `&${param}=${encodeURIComponent(id)}` : ""}${manager ? `&manager=${encodeURIComponent(manager)}` : ""}`;
  return `${tab === "general" && !phone ? "/settings" : query}${section ? `#settings-${section}` : ""}`;
}
