import { formatDate, t } from "../../i18n";
import type { MachineFileEntry } from "../../lib/machine-files-api";

export function formatSize(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes < 0) return "0 B";
  if (bytes < 1024) return `${bytes} B`;
  const units = ["KiB", "MiB", "GiB", "TiB"];
  let value = bytes / 1024;
  let unit = 0;
  while (value >= 1024 && unit < units.length - 1) {
    value /= 1024;
    unit++;
  }
  return `${value >= 10 ? value.toFixed(1) : value.toFixed(2)} ${units[unit]}`;
}

export function formatMtime(iso?: string): string {
  if (!iso) return "";
  const ms = Date.parse(iso);
  if (!Number.isFinite(ms)) return "";
  return formatDate(new Date(ms), { dateStyle: "short", timeStyle: "short" });
}

export function rootKindLabel(kind: string): string {
  switch (kind) {
    case "home":
      return t("machines-files.root_home");
    case "workspace":
      return t("machines-files.root_workspace");
    default:
      return t("machines-files.root_config");
  }
}

export function sensitiveReasonLabel(reason?: string): string {
  switch (reason) {
    case "env":
      return t("machines-files.sensitive_env");
    case "private_key":
      return t("machines-files.sensitive_private_key");
    case "hub_config":
      return t("machines-files.sensitive_hub_config");
    case "credentials":
      return t("machines-files.sensitive_credentials");
    default:
      return t("machines-files.sensitive_protected");
  }
}

export function entryKindLabel(entry: MachineFileEntry): string {
  if (entry.symlink || entry.kind === "symlink") return t("machines-files.kind_symlink");
  if (entry.kind === "dir") return t("machines-files.kind_dir");
  return t("machines-files.kind_file");
}
