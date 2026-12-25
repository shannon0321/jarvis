import { t } from "../i18n";
import type { UIView } from "./extension-ui-model";

/** The fields of a view, by name, as they start: what the extension filled in (never a secret's), toggles "true" / "false". */
export function fieldValues(view: UIView | null | undefined): Record<string, string> {
  const out: Record<string, string> = {};
  for (const s of view?.sections ?? []) {
    for (const it of s.items ?? []) {
      if (it.type !== "field" || !it.name) continue;
      if (it.kind === "secret") out[it.name] = "";
      else if (it.kind === "toggle") out[it.name] = it.value === "true" ? "true" : "false";
      else if (it.kind === "choice") out[it.name] = it.value ?? it.choices?.[0]?.value ?? "";
      else if (it.kind === "multichoice") out[it.name] = it.value ?? "[]";
      else out[it.name] = it.value ?? "";
    }
    // a segmented is a field chosen at once: a submitting button sends its choice too
    for (const it of s.items ?? []) {
      if (it.type === "segmented" && it.name) out[it.name] = it.value ?? it.choices?.[0]?.value ?? "";
    }
  }
  return out;
}

/** The values a submitting button sends: every field of the view, in the order drawn. */
export function submitValues(view: UIView | null | undefined, values: Record<string, string>): Record<string, string> {
  const start = fieldValues(view);
  const out: Record<string, string> = {};
  for (const k of Object.keys(start)) out[k] = values[k] ?? start[k];
  return out;
}

/** A number field typed into that does not read as a number. */
export function numberProblem(text: string): string {
  const s = text.trim();
  return s && !Number.isFinite(Number(s)) ? t("lib-extension-ui.not_a_number") : "";
}
