import { t } from "../i18n";
import { toolDisplayName } from "./turn-labels";
import type { Interaction } from "./types";

type AlwaysCard = Pick<
  Interaction,
  "agent" | "tool_name" | "tool_title" | "tool_name_title" | "always_label" | "always_keys" | "always_honored" | "always_scope"
>;

/** Only older Managers leave the decision or display scope off a permission card. */
export function offersAlways(ix: AlwaysCard): boolean {
  return ix.always_honored ?? (ix.always_scope !== "none" && legacyOffer(ix));
}

function legacyOffer(ix: AlwaysCard): boolean {
  return !ix.agent || ix.agent === "claude" || !!ix.always_label;
}

function legacyScope(ix: AlwaysCard): Interaction["always_scope"] {
  if (!legacyOffer(ix)) return "saved";
  const keys = ix.always_keys ?? [];
  if (keys.length && keys.every((key) => /^tool:(Read|Edit)\(\/\/.*\/\*\*\)$/.test(key))) return "directory";
  if (keys.every((key) => key === `tool:${ix.tool_name}`)) return ix.tool_name === "Bash" ? "commands" : "tool";
  return "saved";
}

export function alwaysScope(ix: AlwaysCard): string {
  if (!offersAlways(ix)) return "";
  if (ix.always_label && (!ix.always_scope || ix.always_scope === "named")) {
    return t("chat-interactions.always_scope_named", { scope: ix.always_label });
  }
  switch (ix.always_scope ?? legacyScope(ix)) {
    case "directory":
      return t("chat-interactions.always_scope_directory");
    case "commands":
      return t("chat-interactions.always_scope_commands");
    case "tool":
      return t("chat-interactions.always_scope_tool", { tool: ix.tool_name_title || ix.tool_title || toolDisplayName(ix.tool_name) });
    default:
      return t("chat-interactions.always_scope_saved");
  }
}
