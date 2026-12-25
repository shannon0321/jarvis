import type { MachineFileEntry, MachineFileListResponse } from "../../lib/machine-files-api";
import { classifySensitivePathClient } from "./fileDiff";

const LARGE_LOG_THRESHOLD = 256 * 1024;

export function isNavigableDir(entry: MachineFileEntry): boolean {
  if (entry.kind === "dir") return true;
  return Boolean(entry.symlink && !entry.link_broken && entry.target_kind === "dir");
}

export function shouldDefaultToTail(entry: MachineFileEntry): boolean {
  const lower = entry.name.toLowerCase();
  if (entry.size >= LARGE_LOG_THRESHOLD && !entry.binary) return true;
  return (lower.endsWith(".log") || lower.endsWith(".out") || lower.endsWith(".jsonl")) && entry.size > 32 * 1024;
}

function joinDisplayPath(dirPath: string, name: string): string {
  const cleanDir = dirPath.replace(/[\\/]+$/, "");
  const cleanName = name.trim();
  if (!cleanName) return cleanDir || dirPath;
  return `${cleanDir}/${cleanName}`;
}

export function classifyTargetPath(dir: MachineFileListResponse, name: string): { sensitive: boolean; reason: string } {
  const trimmed = name.trim();
  const candidates = [
    dir.path ? joinDisplayPath(dir.path, trimmed) : trimmed,
    dir.canonical_path ? joinDisplayPath(dir.canonical_path, trimmed) : "",
  ];
  for (const p of candidates) {
    if (!p) continue;
    const res = classifySensitivePathClient(p);
    if (res.sensitive) return res;
  }
  return { sensitive: false, reason: "" };
}

export function pathIsWithin(path: string, directory: string): boolean {
  const base = directory.replace(/\/+$/, "");
  return path.replace(/\/+$/, "") === base || path.startsWith(`${base}/`);
}
