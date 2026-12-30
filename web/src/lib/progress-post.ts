import { currentLanguage } from "../i18n";
import { ApiError, CLIENT_PLATFORM, CLIENT_VERSION, getToken } from "./api";
import { BASE } from "./base";
import { CLIENT_HEADERS, compatibleEnvelope } from "./compatibility";
import { MANAGER_HEADER } from "./manager-choice";

/** Sends a JSON body and reports the bytes sent (fetch cannot). Rejects with an ApiError carrying the hub's code and
 *  words, a TypeError when the hub can't be reached, or an AbortError. */
interface PostOptions {
  onProgress?: (sent: number, total: number) => void;
  signal?: AbortSignal;
  manager?: string;
}
export type ProgressPost = <T>(path: string, json: unknown, opts: PostOptions) => Promise<T>;

export const xhrPost: ProgressPost = <T,>(path: string, json: unknown, opts: PostOptions) =>
  new Promise<T>((resolve, reject) => {
    const body = JSON.stringify(json);
    const xhr = new XMLHttpRequest();
    let settled = false;
    const finish = (done: () => void) => {
      if (settled) return;
      settled = true;
      opts.signal?.removeEventListener("abort", cancel);
      done();
    };
    const cancel = () => {
      finish(() => reject(new DOMException("aborted", "AbortError")));
      xhr.abort();
    };
    if (opts.signal?.aborted) return reject(new DOMException("aborted", "AbortError"));
    xhr.open("POST", `${BASE}/api/v1${path}`);
    xhr.setRequestHeader("Authorization", `Bearer ${getToken()}`);
    // the hub words its refusals in the interface language (AGENTS/protocol/i18n.md "Protocol")
    xhr.setRequestHeader("Accept-Language", currentLanguage());
    CLIENT_HEADERS.forEach((name) => xhr.setRequestHeader(name, `${CLIENT_PLATFORM}/${CLIENT_VERSION}`));
    if (opts.manager) xhr.setRequestHeader(MANAGER_HEADER, opts.manager);
    xhr.setRequestHeader("Content-Type", "application/json");
    xhr.upload.onprogress = (e) => {
      if (!settled) opts.onProgress?.(e.loaded, e.lengthComputable ? e.total : body.length);
    };
    xhr.onload = () => {
      let data: Record<string, unknown> = {};
      let isJson = false;
      try {
        const parsed = xhr.responseText ? JSON.parse(xhr.responseText) : {};
        isJson = typeof parsed === "object" && parsed !== null && !Array.isArray(parsed);
        if (isJson) data = parsed;
      } catch {
        // a proxy's HTML page says nothing a person can use: the status stands in for it
        data = { error: /^\s*</.test(xhr.responseText) ? "" : xhr.responseText };
      }
      if (xhr.status >= 200 && xhr.status < 300) return finish(() => resolve(compatibleEnvelope(data) as T));
      const msg = typeof data.error === "string" && data.error ? data.error : `HTTP ${xhr.status}`;
      finish(() => reject(new ApiError(xhr.status, msg, data, isJson, xhr.getResponseHeader("X-Request-Id") ?? undefined)));
    };
    xhr.onerror = () => finish(() => reject(new TypeError("network")));
    xhr.onabort = () => finish(() => reject(new DOMException("aborted", "AbortError")));
    opts.signal?.addEventListener("abort", cancel, { once: true });
    xhr.send(body);
  });
