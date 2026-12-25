// Why a task's Agent did not start, in words for everyone (#8237; iOS `StartFailureWords`). The hub's reason is often a
// raw error ("rpc: connection closed", "context deadline exceeded"); that stays for the task's details. The hand-off card
// and the Needs you row say the cause in a few plain words when the error names a known one, keep a sentence the hub
// already wrote for people (in the owner's language, or a whole English sentence), and otherwise point to details when available. The
// Needs you row reads its plan task's code first (lib/start-retry.ts startFailureCodeLine, #10365).
import { t } from "../i18n";

export type StartFailureCause = "connection_lost" | "offline" | "timed_out" | "not_allowed" | "needs_update" | "no_folder" | "workdir_gone";

/** The cause the start's coded refusal names (its plan task's `error_code`): the hub's codes for a dropped link, a
 *  timeout, a node that predates the start, and missing/removed working directories. They decide before any text. */
function codedCause(code: string | undefined): StartFailureCause | undefined {
  switch (code) {
    case "node_unreachable":
      return "connection_lost";
    case "timeout":
      return "timed_out";
    case "node_outdated":
      return "needs_update";
    case "no_folder":
      return "no_folder";
    case "workdir_gone":
      return "workdir_gone";
  }
}

/** The known cause in the raw text of a start that carries no code, by the words Go, the node and the hub's own
 *  sentences use (the hub's `connectionReason` groups, plus a dropped link); undefined when none is known. */
export function startFailureCause(raw: string): StartFailureCause | undefined {
  const text = raw.toLowerCase();
  if (/connection (?:closed|reset|lost)|broken pipe|node exited|连接断了|(?:^|[^a-z])eof(?:[^a-z]|$)/.test(text)) return "connection_lost"; // i18n-ignore: matches the hub's text
  if (/deadline exceeded|timed out|timeout|超时/.test(text)) return "timed_out"; // i18n-ignore: matches the hub's text
  if (/permission denied|unauthori[sz]ed|forbidden|access denied|publickey|authentication failed/.test(text)) return "not_allowed";
  if (/unknown method|version mismatch|protocol version|incompatible/.test(text)) return "needs_update";
  if (/offline|not connected|no route|unreachable|connection refused|no such host|could not resolve|its computer is unavailable|离线|不在线/.test(text)) return "offline"; // i18n-ignore: matches the hub's text
  if (/(?:original working directory|原工作(?:树)?目录).*(?:removed|gone|清理|移除)|is no longer on this computer|已经没有.+这个文件夹/.test(text)) return "workdir_gone"; // i18n-ignore: matches the hub's text
  if (/\bdirectory\b.*\bdoes not exist\b|no such file or directory|不存在目录|目录不存在|folder .* doesn['’]t exist|\bis not a directory\b|不是(?:一个)?目录/.test(text)) return "no_folder"; // i18n-ignore: matches the hub's text
  return undefined;
}

/** Written for people: in Chinese (the hub writes its sentences in the owner's language), or an English
 *  sentence that starts with a capital and ends with a full stop. Errors from programs are neither. */
function readsAsSentence(text: string): boolean {
  if (/[\u4e00-\u9fff]/.test(text)) return true;
  return /^[A-Z]/.test(text) && text.includes(" ") && /[.!?]$/.test(text);
}

/** The reason for people: the cause in words (its code's, else its text's), the hub's own sentence, or undefined. */
export function startFailurePlain(raw: string, code?: string): string | undefined {
  const coded = codedCause(code);
  if (coded) return t(`assistant-tasks.start_cause_${coded}`);
  // Remove only the hub's stop/confirmation wrappers and bare RPC method prefixes (e.g. "session.start: ").
  const text = raw.trim()
    .replace(/^continues: cannot (?:stop agent [^/\s]+\/\S+ on to-do \S+|confirm agent [^/\s]+\/\S+ stopped):(?:\s+|$)/, "")
    .replace(/^[a-z][a-z0-9_]*\.[a-z][a-z0-9_]*:\s+/, "");
  if (!text || text.startsWith("continues:")) return undefined;
  const sentence = readsAsSentence(text);
  // Quoted file paths in an actionable error can contain words like "timeout".
  const cause = startFailureCause(sentence ? text.replace(/"(?:[^"\\]|\\.)*"/g, "") : text);
  if (cause) return t(`assistant-tasks.start_cause_${cause}`);
  return sentence ? text : undefined;
}

/** The hand-off card's line: "Didn't start: <why>", or that the details say why. */
export function startFailureCardLine(raw: string, canOpen: boolean, code?: string): string {
  const plain = startFailurePlain(raw, code);
  if (plain) return t("assistant-tasks.start_failed", { error: plain });
  return canOpen ? t("assistant-tasks.start_failed_details") : t("assistant-tasks.start_failed_short");
}
