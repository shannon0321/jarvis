import { t } from "../i18n";

/** PR/MR links allow only http(s); merge_requests paths use MR !N, while other labels keep their existing form. */
export function prLink(raw?: string): { url: string; text: string; label: string } | null {
  const url = raw?.trim() ?? "";
  let u: URL;
  try {
    u = new URL(url);
  } catch {
    return null;
  }
  if (u.protocol !== "https:" && u.protocol !== "http:") return null;
  const mr = /\/merge_requests\/(\d+)\/?$/.exec(u.pathname)?.[1];
  const n = /\/(\d+)\/?$/.exec(u.pathname)?.[1];
  const text = mr ? t("todos.stage_mr_n", { n: mr }) : n ? t("todos.stage_pr_n", { n }) : t("todos.stage_pr");
  return { url, text, label: t("todos.stage_pr_label", { pr: text, host: u.host }) };
}
