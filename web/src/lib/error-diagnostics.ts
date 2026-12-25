import { isChunkError } from "./chunk-error";
import { runningEntry } from "./web-shell";

export type DiagnosticCategory = "chunk_load" | "null_access" | "react_render" | "render";

export function errorCategory(error: unknown): DiagnosticCategory {
  if (isChunkError(error)) return "chunk_load";
  const message = error instanceof Error ? error.message : typeof error === "string" ? error : "";
  if (/Cannot (?:read|set) properties of (?:null|undefined)\b/.test(message)) return "null_access";
  if (/^Minified React error #\d+\b/.test(message)) return "react_render";
  return "render";
}

export function webBuild(doc: Document): string {
  return /^\/assets\/main-([\w-]{8,32})\.js$/.exec(runningEntry(doc) ?? "")?.[1] ?? "";
}
