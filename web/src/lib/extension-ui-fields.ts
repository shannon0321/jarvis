import { isObject, readAction } from "./extension-ui-read";
import type { UIAction, UIChoice } from "./extension-ui-model";

export const text = (value: unknown): string | undefined => typeof value === "string" ? value : undefined;
export const finite = (value: unknown): number | undefined => typeof value === "number" && Number.isFinite(value) ? value : undefined;
export const bool = (value: unknown): boolean | undefined => typeof value === "boolean" ? value : undefined;
export const array = (value: unknown): value is unknown[] => Array.isArray(value);

/** Read an ordered collection whose members are all needed for the component. */
export function readList<T>(value: unknown, read: (entry: unknown) => T | undefined): T[] | undefined {
  if (!array(value)) return undefined;
  const entries: T[] = [];
  for (const entry of value) {
    const decoded = read(entry);
    if (decoded === undefined) return undefined;
    entries.push(decoded);
  }
  return entries;
}

export function readChoice(raw: unknown): UIChoice | undefined {
  if (!isObject(raw) || typeof raw.value !== "string") return undefined;
  return { value: raw.value, ...(typeof raw.title === "string" ? { title: raw.title } : {}) };
}

export function readBadge(raw: unknown) {
  if (!isObject(raw) || typeof raw.text !== "string") return undefined;
  return { text: raw.text, ...(typeof raw.tone === "string" ? { tone: raw.tone } : {}) };
}

export function readAvatar(raw: unknown) {
  if (!isObject(raw)) return undefined;
  const out: { url?: string; text?: string; ref?: string; path?: string } = {};
  for (const field of ["url", "text", "ref", "path"] as const) {
    const value = text(raw[field]);
    if (value !== undefined) out[field] = value;
  }
  return out;
}

export function readButton(raw: unknown): { title: string; action: UIAction; tone?: string } | undefined {
  if (!isObject(raw) || typeof raw.title !== "string") return undefined;
  const action = readAction(raw.action);
  if (!action) return undefined;
  return { title: raw.title, action, ...(typeof raw.tone === "string" ? { tone: raw.tone } : {}) };
}

export function readButtons(raw: unknown) {
  return array(raw) ? raw.map(readButton).filter((button) => button !== undefined) : undefined;
}

export function readFact(raw: unknown) {
  if (!isObject(raw) || typeof raw.value !== "string") return undefined;
  return {
    value: raw.value,
    ...(typeof raw.label === "string" ? { label: raw.label } : {}),
    ...(typeof raw.icon === "string" ? { icon: raw.icon } : {}),
  };
}
