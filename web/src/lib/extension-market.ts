// Extension markets: markets the hub reads (an index persona-extensions.json on a site or a GitHub
// repository), their catalog, and installing, upgrading and removing from it. A full-rights device may: the package is
// pinned by the index's sha256 and nothing installs before the user has seen what it may do (the preview's
// permissions digest). The admin UI has the same routes under /api/v1/admin/extensions/-/ (its api.ts), the same words
// (here).
import { listOf } from "./extension-api";
import { type ExtensionPermission } from "./extensions";
import { type DependencyState, type PackMember } from "./extension-model";
import { t } from "../i18n";

/** One market the hub reads (its token, if any, is never sent back). */
export interface Market {
  id: string;
  spec: string;
  name: string;
  description?: string;
  homepage?: string;
  has_token: boolean;
  /** How many extensions its index has. */
  extensions: number;
  warnings?: string[];
  /** Why the last read failed; the extensions it had before stay listed. */
  error?: string;
  fetched_at?: string;
  /** When this market's package-download statistics were last updated. */
  downloads_updated_at?: string;
  added_at?: string;
  /** How its index is signed (a hub with market signatures, #1848). */
  signature?: MarketSignature;
}

/** A catalog's verification status. key_changed is an saved pin mismatch, never a request to trust a key. */
interface MarketSignature {
  state: string;
  key_id?: string;
}

/** One extension of a market, as the hub sees it against what is installed. */
export interface CatalogItem {
  market: string;
  market_name: string;
  id: string;
  name: string;
  version: string;
  description?: string;
  /** Public catalog artwork: absolute HTTPS without URL credentials; absent on older hubs. */
  icon_url?: string;
  /** Cumulative package downloads across all versions, not users or Persona installations. Explicit zero is meaningful. */
  downloads?: number;
  downloads_updated_at?: string;
  publisher?: string;
  homepage?: string;
  tags?: string[];
  contributes?: Record<string, string[]>;
  permissions?: ExtensionPermission[];
  /** Why this hub cannot install it (no package for its platform, needs a newer hub). */
  problem?: string;
  /** The installed version, if any. */
  installed?: string;
  installed_source?: string;
  from_this_market?: boolean;
  upgradable?: boolean;
  /** Source metadata alone never reserves an installed alias. */
  replaces?: string;
  /** Installed predecessor only after the hub verifies this market's ownership. */
  rename_from?: string;
}

export interface Catalog {
  markets: Market[];
  extensions: CatalogItem[];
  platform?: string;
}

/** What installing (or upgrading) would do, before it does: POST …/catalog/preview. */
export interface MarketPreview {
  preview_id: string;
  manifest: { id: string; name: string; version: string; description?: string; publisher?: string; homepage?: string; contributes?: Record<string, unknown[]>; extension_pack?: PackMember[] };
  depends?: DependencyState[];
  bundle?: MarketPreview[];
  unresolved?: string[];
  permissions: ExtensionPermission[];
  permissions_digest: string;
  warnings?: string[];
  expires_at: string;
  upgrade?: boolean;
  /** The committed predecessor explicitly being upgraded, never a new install target. */
  rename_from?: string;
  from?: string;
  more_permissions?: boolean;
  added_permissions?: ExtensionPermission[];
  market?: string;
}

// ── the hub ─────────────────────────────────────────────

/** A market as either kind of hub sends it: how many extensions under `extensions` (or `plugins`). */
export const marketView = (m: Market & { plugins?: number }): Market => {
  const { plugins, ...rest } = m;
  return { ...rest, extensions: m.extensions ?? plugins ?? 0 };
};


export function catalogQuery(q?: string, market?: string, refresh?: boolean): string {
  const p = new URLSearchParams();
  if (q?.trim()) p.set("q", q.trim());
  if (market) p.set("market", market);
  if (refresh) p.set("refresh", "1");
  const s = p.toString();
  return s ? `?${s}` : "";
}

/** A catalog as either kind of hub sends it (the list under `extensions`, or `plugins`). */
export const catalogOf = (c: Catalog & { plugins?: CatalogItem[] }): Catalog => {
  const markets = (c.markets ?? []).map(marketView);
  const extensions = listOf<CatalogItem>(c);
  return { markets, extensions, ...(c.platform ? { platform: c.platform } : {}) };
};
export interface ExtensionRemovalResult {
  ok: boolean;
  /** The extension is gone, but these files need manual cleanup. Older hubs omit this. */
  warnings?: string[] | null;
}

// ── words and rules ─────────────────────────────────────

/**
 * A market read with git (`git:<url>[#branch]`, or a bare `git@host:path.git`): the hub's own SSH credentials, no
 * token. The address itself is never checked here: the hub reads it and says what is wrong (#1373).
 */
export const isGitMarket = (spec: string) => /^(git:|git@|ssh:\/\/)/.test(spec.trim());

/** The icon a market gets: its kind of source. */
export const marketKind = (spec: string): "github" | "git" | "web" => (spec.startsWith("github:") ? "github" : isGitMarket(spec) ? "git" : "web");

/**
 * A GitHub market without a token: GitHub allows 60 reads an hour per public IP, shared by every device behind the
 * same network, so this is the market an error leaves fixable here. A token raises the limit to 5,000, public repos
 * included.
 */
export const wantsGitHubToken = (m: Pick<Market, "spec" | "has_token">) => isGitHubMarket(m) && !m.has_token;

/** A market read through GitHub's API (github:owner/repo), the kind a GitHub token is for. */
export const isGitHubMarket = (m: Pick<Market, "spec">) => m.spec.startsWith("github:");

/**
 * GitHub's page for a new fine-grained token, filled in for a market: a name, what it
 * is for, a year. It needs no permission at all: such a token always reads public repositories, which is what lifts the
 * hourly limit; a private market's repository is chosen on that page.
 */
export const GITHUB_TOKEN_URL =
  "https://github.com/settings/personal-access-tokens/new?" +
  new URLSearchParams({
    name: "Persona hub extension markets",
    description: "Lets a Persona hub read its GitHub extension markets (read-only).",
    expires_in: "365",
  }).toString();

/** The words under the add form's address field, and its placeholder: the three ways to write one. */
export const MARKET_SPEC_PLACEHOLDER = t("lib-extension-market.spec_placeholder");
export const MARKET_SPEC_HINT = t("lib-extension-market.spec_hint");

export type ItemState = { kind: "install" | "upgrade" | "installed" | "problem" | "elsewhere"; label: string; tone: "accent" | "green" | "orange" | "red" | "gray" };

/** Where a catalog extension stands on this hub, and what the button does. */
export function itemState(it: CatalogItem): ItemState {
  if (it.installed && it.upgradable) {
    if (it.problem) return { kind: "problem", label: t("lib-extension-market.installed_version", { version: it.installed }), tone: "gray" };
    return { kind: "upgrade", label: t("lib-extension-market.upgradable"), tone: "accent" };
  }
  if (it.installed) {
    if (it.installed_source && it.installed_source !== "installed") return { kind: "elsewhere", label: it.installed_source === "builtin" ? t("lib-extension-market.builtin") : t("lib-extension-market.in_hub_json"), tone: "gray" };
    return { kind: "installed", label: t("lib-extension-market.installed_version", { version: it.installed }), tone: "green" };
  }
  if (it.problem) return { kind: "problem", label: t("lib-extension-market.cant_install"), tone: "orange" };
  return { kind: "install", label: t("lib-extension-market.not_installed"), tone: "gray" };
}

/** Uninstalling from here: only an extension this market installed. */
export const canUninstall = (it: CatalogItem) => Boolean(it.installed && it.from_this_market);

/** A market's line under its name: how many extensions, when it was read, whether it has a token. */
export function marketLine(m: Market, ago: (iso?: string) => string): string {
  return [t("lib-extension-market.extensions_count", { count: m.extensions }), m.fetched_at ? t("lib-extension-market.read_ago", { ago: ago(m.fetched_at) }) : t("lib-extension-market.never_read"), m.has_token ? t("lib-extension-market.has_token") : "", signatureText(m.signature)]
    .filter(Boolean)
    .join(" · ");
}

const SIGNATURES: Record<string, string> = {
  verified: t("lib-extension-market.sig_verified"),
  signed: t("lib-extension-market.sig_verified"),
  unsigned: t("lib-extension-market.sig_unsigned"),
  invalid: t("lib-extension-market.sig_invalid"),
  missing: t("lib-extension-market.sig_missing"),
  key_changed: t("lib-extension-market.sig_key_changed"),
};

/** How the market's index is signed (#1848); "" from a hub that does not say. */
function signatureText(s?: MarketSignature): string {
  if (!s?.state) return "";
  return SIGNATURES[s.state] ?? t("lib-extension-market.sig_state", { state: s.state });
}

/** A market's address as people read it. */
export function specLabel(spec: string): string {
  if (spec.startsWith("github:")) return spec.slice("github:".length);
  if (spec.startsWith("git:")) return spec.slice("git:".length);
  try {
    const u = new URL(spec);
    return u.host + (u.pathname === "/" ? "" : u.pathname);
  } catch {
    return spec;
  }
}

/** Consent names the identity transition even when no additional permissions are requested. */
export const renameConsent = (pv: Pick<MarketPreview, "manifest" | "rename_from">) => pv.rename_from
  ? t("lib-extension-market.rename_detail", { from: pv.rename_from, to: pv.manifest.id }) : "";

/** The button that agrees: explicit rename, install, or upgrade. */
export const agreeLabel = (pv: MarketPreview) => pv.rename_from ? t("lib-extension-market.agree_rename")
  : (pv.upgrade ? (pv.more_permissions ? t("lib-extension-market.agree_upgrade_more") : t("lib-extension-market.upgrade")) : t("lib-extension-market.agree_install"));

// ── the settings route (?tab=extensions&extension=…) ──────────

