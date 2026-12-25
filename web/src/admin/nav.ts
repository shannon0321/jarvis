// The admin sections, in order. A new section (hub updates #284, settings #287) is one more entry here plus its page.
// advanced: what most people never need (one hub, the node service on every other
// computer); the navigation shows these under "Advanced".
import { t } from "../i18n";
import type { IconName } from "../ui/icons";

export type Page = "overview" | "machines" | "peers" | "devices" | "extensions" | "usage" | "network";

export const NAV: { page: Page; label: string; icon: IconName; advanced?: boolean }[] = [
  { page: "overview", label: t("admin-nav.overview"), icon: "gauge" },
  { page: "machines", label: t("admin-nav.machines"), icon: "machine" },
  { page: "devices", label: t("admin-nav.devices"), icon: "phone" },
  { page: "extensions", label: t("admin-nav.extensions"), icon: "extension" },
  { page: "usage", label: t("admin-nav.usage"), icon: "activity" },
  { page: "network", label: t("admin-nav.network"), icon: "shieldCheck" },
  { page: "peers", label: t("admin-nav.peers"), icon: "mesh", advanced: true },
];
