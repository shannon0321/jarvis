// A model and its effort in the few characters a pill or a menu's row has for them.
import { t } from "../i18n";
import { effortTitle } from "./session-actions";

/** An effort where there is little room: English shortens "Very high" to "Extra" (tooltips and the panel keep the full name);
 *  other languages say it in full. */
export function pillEffort(id: string): string {
  return id === "xhigh" ? t("chat-modelpill.effort_xhigh_short") : effortTitle(id);
}

/** A model's name where there is little room: a trailing qualifier in brackets left out ("Default (recommended)" → "Default",
 *  "GPT-5 (beta)" → "GPT-5"), except a context size, which names another model and stays as a short mark, as the chat's
 *  model names have it ("Opus 5.5 (1M context)" and "Opus 5.5 [1m]" → "Opus 5.5 1M"). A pill's tooltip and accessible
 *  name keep the whole name. */
export function pillShortName(name: string): string {
  const m = /^(.*?)\s*[(（[]([^()（）[\]]*)[)）\]]\s*$/u.exec(name);
  const base = m?.[1].trim();
  if (!m || !base) return name;
  const size = /^(\d+(?:\.\d+)?)\s*([km])(?:\s*(?:context|ctx|tokens?|上下文))?$/iu.exec(m[2].trim());
  return size ? `${base} ${size[1]}${size[2].toUpperCase()}` : base;
}
