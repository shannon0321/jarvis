// Avatar for Feishu people pickers (ui/LarkPeoplePicker.tsx): renders the hub's avatar route when available and falls
// back to a neutral or tinted monogram when no picture is present or loading fails.
import { useState, type CSSProperties } from "react";
import { withToken } from "../lib/media-url";
import { useItemManager, withManager } from "../lib/manager-choice";
import { cx } from "./atoms";

const PURPLE = "color-mix(in srgb, var(--accent) 55%, var(--red))";
const tint = (c: string, pct = 16) => `color-mix(in srgb, ${c} ${pct}%, transparent)`;

const MONO: CSSProperties[] = [
  { color: "var(--accent-ink)", background: "var(--accent-tint)" },
  { color: "var(--green)", background: "var(--green-tint)" },
  { color: PURPLE, background: tint(PURPLE) },
  { color: "var(--ink-2)", background: "var(--field)" },
];

const LARK_CDN_HOST = /(?:^|\.)(?:feishucdn\.com|larksuitecdn\.com|feishu\.cn|larksuite\.com|larkoffice\.com)$/i;
const RESOURCE_KEY = /^[a-zA-Z0-9_./:+-]{1,500}$/;
const LARK_MEDIA = "/api/v1/lark/media/";

function hash(s: string) {
  let h = 0;
  for (const ch of s) h = (h * 31 + (ch.codePointAt(0) ?? 0)) | 0;
  return Math.abs(h);
}

function avatarPixels(size: number): number {
  return Math.ceil(size * (globalThis.devicePixelRatio || 1));
}

function larkStaticResourceKey(s: string): string | undefined {
  let url: URL;
  try {
    url = new URL(s);
  } catch {
    return undefined;
  }
  if (url.protocol !== "https:" || !LARK_CDN_HOST.test(url.hostname)) return undefined;
  const match = /\/static-resource\/v1\/([^/~?]+)/.exec(url.pathname);
  if (!match?.[1]) return undefined;
  let key: string;
  try {
    key = decodeURIComponent(match[1]);
  } catch {
    return undefined;
  }
  return RESOURCE_KEY.test(key) ? key : undefined;
}

function hubMediaURL(s: string | undefined): string | undefined {
  if (!s) return undefined;
  for (const prefix of ["/api/media/", "/agent/v1/media/"]) {
    if (s.startsWith(prefix)) return LARK_MEDIA + s.slice(prefix.length);
  }
  const key = larkStaticResourceKey(s);
  if (key) return LARK_MEDIA + encodeURIComponent(key);
  return s;
}

/** Read older Feishu portraits through the same account's media route. Some gateways only return a bare key. */
export function larkAvatarSrc(avatar: string | undefined, account: number | undefined, pixels: number): string | undefined {
  if (!avatar) return;
  let key = avatar;
  if (avatar.startsWith("/") || avatar.includes("://")) {
    const path = hubMediaURL(avatar);
    if (!path?.startsWith(LARK_MEDIA)) return;
    const [raw, query] = path.slice(LARK_MEDIA.length).split("?");
    try { key = decodeURIComponent(raw); } catch { return; }
    if (account === undefined && query) {
      const hint = new URLSearchParams(query).get("ol_account");
      if (hint) {
        if (!/^\+?\d+$/.test(hint)) return;
        account = Number(hint);
      }
    }
  }
  if (!RESOURCE_KEY.test(key) || key.split("/").some((p) => !p || p === "." || p === "..")) return;
  if (account !== undefined && (!Number.isInteger(account) || account < 1 || account > 999_999_999)) return;
  const size = Math.min(624, Math.max(24, Math.ceil(pixels / 24) * 24));
  return LARK_MEDIA + encodeURIComponent(key) + (account ? `?ol_account=${account}&` : "?") + `size=${size}`;
}

export interface LarkAvatarProps {
  name: string;
  size?: number;
  square?: boolean;
  neutral?: boolean;
  avatarURL?: string;
  avatar?: string;
  account?: number;
  manager?: string;
}

export function LarkAvatar({ name, size = 40, square, neutral, avatarURL, avatar, account, manager }: LarkAvatarProps) {
  const owner = useItemManager();
  const src = avatar && !avatarURL?.startsWith("/api/v1/avatars/") ? larkAvatarSrc(avatar, account, avatarPixels(size)) : undefined;
  const picture = avatarURL?.startsWith("/api/v1/avatars/")
    ? `${avatarURL}${avatarURL.includes("?") ? "&" : "?"}size=${avatarPixels(size)}`
    : src;
  const path = picture && withManager(picture, manager ?? owner);
  const [failed, setFailed] = useState<string>();
  const shape = square ? "rounded-[10px]" : "rounded-full";
  if (path && failed !== path) {
    return (
      <img
        src={withToken(path)}
        alt=""
        width={size}
        height={size}
        onError={() => setFailed(path)}
        className={cx("shrink-0 object-cover shadow-hairline", shape)}
        style={{ width: size, height: size }}
      />
    );
  }
  const first = [...name.trim()][0] ?? "?";
  return (
    <span
      aria-hidden
      className={cx("flex shrink-0 items-center justify-center font-semibold", shape)}
      style={{ width: size, height: size, fontSize: Math.round(size * 0.4), ...(neutral ? MONO[3] : MONO[hash(name) % MONO.length]) }}
    >
      {first.toUpperCase()}
    </span>
  );
}
