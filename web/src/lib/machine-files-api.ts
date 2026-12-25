import { currentLanguage } from "../i18n";
import { api, ApiError, enc, getToken } from "./api";
import { BASE } from "./base";

export interface MachineFileRoot {
  id: string;
  label: string;
  path: string;
  kind: "home" | "workspace" | "config" | string;
  exists: boolean;
}

export interface MachineFileRootsResponse {
  home: string;
  os: string;
  roots: MachineFileRoot[];
}

export interface MachineFileEntry {
  name: string;
  path: string;
  kind: "dir" | "file" | "symlink" | "other" | string;
  size: number;
  mode: string;
  perm: number;
  mtime?: string;
  symlink?: boolean;
  link_target?: string;
  link_broken?: boolean;
  target_kind?: string;
  sensitive?: boolean;
  sensitive_reason?: string;
  binary?: boolean;
}

export interface MachineFileListResponse {
  path: string;
  canonical_path: string;
  parent?: string;
  entries: MachineFileEntry[];
  total: number;
  truncated?: boolean;
}

export interface MachineFilePreviewResponse {
  path: string;
  canonical_path: string;
  name: string;
  size: number;
  mode: string;
  perm: number;
  mtime?: string;
  mime: string;
  revision: string;
  sha256?: string;
  editable?: boolean;
  edit_max_bytes?: number;
  symlink?: boolean;
  link_target?: string;
  sensitive?: boolean;
  sensitive_reason?: string;
  binary?: boolean;
  text?: string;
  bytes_read: number;
  truncated?: boolean;
  max_bytes: number;
}

export interface MachineFileTailResponse {
  path: string;
  canonical_path: string;
  name: string;
  size: number;
  mtime?: string;
  mime: string;
  revision: string;
  sensitive?: boolean;
  sensitive_reason?: string;
  binary?: boolean;
  text?: string;
  lines: number;
  requested_lines: number;
  bytes_read: number;
  offset: number;
  truncated?: boolean;
}

export interface MachineFileWriteResponse {
  path: string;
  canonical_path: string;
  name: string;
  size: number;
  mode: string;
  perm: number;
  mtime: string;
  revision: string;
  sha256: string;
  sensitive?: boolean;
  sensitive_reason?: string;
}

export interface MachineFileCreateResponse {
  entry: MachineFileEntry;
  canonical_path: string;
  revision?: string;
  sha256?: string;
}

export interface MachineFileRenameResponse {
  old_path: string;
  path: string;
  canonical_path: string;
  name: string;
  entry: MachineFileEntry;
}

export interface MachineFileDeleteResponse {
  path: string;
  canonical_path: string;
  kind: string;
  deleted: boolean;
}

function filesPath(mid: string) {
  return `/machines/${enc(mid)}/files`;
}

export function listMachineFileRoots(mid: string, signal: AbortSignal) {
  return api<MachineFileRootsResponse>(`${filesPath(mid)}/roots`, { signal });
}

export function listMachineFiles(mid: string, path: string, signal: AbortSignal) {
  const query = path ? `?path=${enc(path)}` : "";
  return api<MachineFileListResponse>(`${filesPath(mid)}/list${query}`, { signal });
}

export function previewMachineFile(mid: string, path: string, signal: AbortSignal) {
  return api<MachineFilePreviewResponse>(`${filesPath(mid)}/preview?path=${enc(path)}`, { signal });
}

export function tailMachineFile(mid: string, path: string, lines: number, signal: AbortSignal) {
  return api<MachineFileTailResponse>(`${filesPath(mid)}/tail?path=${enc(path)}&lines=${lines}`, { signal });
}

export function saveMachineFile(
  mid: string,
  file: Pick<MachineFilePreviewResponse, "path" | "mtime" | "sha256" | "revision">,
  text: string,
  confirmSensitive: boolean,
) {
  return api<MachineFileWriteResponse>(`${filesPath(mid)}/content`, {
    method: "PUT",
    json: {
      path: file.path,
      text,
      expected_mtime: file.mtime,
      expected_sha256: file.sha256,
      expected_revision: file.revision,
      confirm_sensitive: confirmSensitive,
    },
  });
}

export function createMachineFile(
  mid: string,
  dir: string,
  name: string,
  kind: "file" | "dir",
  text: string,
  confirmSensitive: boolean,
) {
  return api<MachineFileCreateResponse>(`${filesPath(mid)}/create`, {
    method: "POST",
    json: { dir, name, kind, text: kind === "file" ? text : undefined, confirm_sensitive: confirmSensitive },
  });
}

export function renameMachineFile(mid: string, path: string, destPath: string, confirmSensitive: boolean) {
  return api<MachineFileRenameResponse>(`${filesPath(mid)}/entry`, {
    method: "PATCH",
    json: { path, dest_path: destPath, confirm_sensitive: confirmSensitive },
  });
}

export function deleteMachineFile(mid: string, path: string, confirmSensitive: boolean) {
  return api<MachineFileDeleteResponse>(`${filesPath(mid)}/entry`, {
    method: "DELETE",
    json: { path, confirm_sensitive: confirmSensitive },
  });
}

export function machineFileDownloadURL(mid: string, path: string): string {
  return `${BASE}/api/v1${filesPath(mid)}/download?path=${enc(path)}&token=${enc(getToken())}`;
}

export function uploadMachineFile(
  mid: string,
  file: File,
  options: {
    dir: string;
    overwrite?: boolean;
    confirmSensitive?: boolean;
    signal: AbortSignal;
    onProgress: (sent: number, total: number) => void;
  },
): Promise<{ size: number }> {
  const { dir, overwrite, confirmSensitive, signal, onProgress } = options;
  const query = [`dir=${enc(dir)}`, `name=${enc(file.name)}`];
  if (overwrite) query.push("overwrite=1");
  if (confirmSensitive) query.push("confirm_sensitive=1");

  return new Promise((resolve, reject) => {
    signal.throwIfAborted();
    const xhr = new XMLHttpRequest();
    const cancel = () => {
      xhr.abort();
      finish(() => reject(signal.reason));
    };
    const finish = (complete: () => void) => {
      signal.removeEventListener("abort", cancel);
      xhr.upload.onprogress = null;
      xhr.onabort = xhr.onerror = xhr.onload = null;
      complete();
    };

    xhr.open("POST", `${BASE}/api/v1${filesPath(mid)}/upload?${query.join("&")}`);
    xhr.setRequestHeader("Authorization", `Bearer ${getToken()}`);
    xhr.setRequestHeader("Accept-Language", currentLanguage());
    xhr.setRequestHeader("Content-Type", "application/octet-stream");

    xhr.upload.onprogress = (event) => onProgress(event.loaded, event.lengthComputable ? event.total : file.size);
    xhr.onabort = () => finish(() => reject(new DOMException("aborted", "AbortError")));
    xhr.onerror = () => finish(() => reject(new TypeError("network")));
    xhr.onload = () => {
      let body: Record<string, unknown> = {};
      try {
        const parsed = JSON.parse(xhr.responseText);
        if (parsed && typeof parsed === "object" && !Array.isArray(parsed)) body = parsed;
      } catch {
        // A proxy can reply without a JSON body.
      }
      if (xhr.status >= 200 && xhr.status < 300) {
        const { size } = body;
        finish(() => typeof size === "number" ? resolve({ size }) : reject(new TypeError("Invalid upload receipt")));
      } else {
        const message = typeof body.error === "string" && body.error ? body.error : `HTTP ${xhr.status}`;
        finish(() => reject(new ApiError(xhr.status, message, body)));
      }
    };
    signal.addEventListener("abort", cancel, { once: true });
    try {
      xhr.send(file);
    } catch (error) {
      finish(() => reject(error));
    }
  });
}
