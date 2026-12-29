import { itemHeaders } from "./manager-choice";
// Loaded only when a launch is delivered, after the local conversation has painted.
import { t } from "../i18n";
import { agentId } from "./agent-kind";
import { ApiError, errorText, isAbort, isTransient, sessionPath } from "./api";
import { quotePath, releaseAttachments, sendFile } from "./attachments";
import { contextError } from "./context-errors";
import { withFiles } from "./composer-files";
import type { AttachedFile } from "./timeline-types";
import { imageLimitsFor, MAX_PICTURE_SOURCE, pictureRoom } from "./image-limits";
import { toast } from "./toast";
import { launchHasFirstTurn } from "./launch-handoff";
import { apiOp } from "./ops";
import { href, navigate } from "./router";
import { getState, putLaunch, upsertSession } from "./store";
import { ultracodeErrorText, ultracodeRefused } from "./ultracode";
import { launchOpIds, type AgentLaunch } from "./new-agent";
import type { Session } from "./types";

// Older nodes could refuse an empty start before allocating a session.
// A lost or partial creation must never turn into a second creation.
function promptRefusal(e: unknown) {
  if (!(e instanceof ApiError) || e.status !== 409 || e.body.created || e.body.session_id ||
      (e.body.delivered !== undefined && e.body.delivered !== "none")) return;
  if (e.code === "codex_needs_prompt") return "legacy";
  if (e.code === "work_prompt_required") return "required";
}

// The legacy refusal belongs to the previous operation. Preserve a launcher's
// own inline choice when a refusal or a confirmed restart begins a fresh one.
function nextAttempt(launch: AgentLaunch) {
  return { ...launchOpIds(), promptSentAt: undefined, inlinePrompt: launch.inlinePrompt === "legacy" ? undefined : launch.inlinePrompt };
}

/** One step of a start under its op id. A repeat can come back 202: the first try still running (ask again; the hub
 *  waits about 10 s each time), or lost to a hub restart (nobody knows how it went). */
async function launchOp<T>(path: string, opId: string, signal: AbortSignal, json: unknown, headers?: Record<string, string>): Promise<T> {
  for (;;) {
    const r = await apiOp<T & { state?: string; launcher_note?: string; session?: Session }>(path, { method: "POST", signal, json, opId, headers });
    if (r.state === "unknown") throw new ApiError(202, t("lib-new-agent.outcome_unknown"), { delivered: "unknown" });
    if (r.state === "pending") continue;
    // a default launcher the computer lacks gave way to another (#4661): said once, as for the main chat; loaded only
    // then, so New Agent's first screen does not carry it
    if (r.launcher_note) void import("./assistant-start").then((m) => m.showLauncherNote(`${r.session?.machine_id}/${r.session?.session_id}`, r.launcher_note));
    return r;
  }
}

export async function deliverLaunch(id: string, clearDraft?: string) {
  let launch: AgentLaunch = getState().launches[id];
  if (!launch || (launch.phase !== "failed" && launch.phase !== "creating")) return;
  if (launch.uncertain && !confirm(launch.session ? t("startingagent.resend_confirm") : t("startingagent.restart_confirm"))) return;
  const controller = new AbortController();
  const deadline = setTimeout(() => controller.abort(), 240_000);
  const update = (patch: Partial<AgentLaunch>) => {
    launch = { ...launch, ...patch };
    if (getState().launches[id]) putLaunch(launch);
  };
  const hasFirstTurn = launchHasFirstTurn(launch);
  update({ phase: launch.session ? "uploading" : "creating", error: undefined, uncertain: false, clearable: undefined, draft: undefined,
    ...(launch.uncertain && nextAttempt(launch)) });
  try {
    const imageBytes = launch.attachments.filter((a) => a.mime.startsWith("image/")).reduce((total, a) => total + Math.ceil(a.file.size / 3) * 4, 0);
    if (imageBytes + new TextEncoder().encode(launch.text).byteLength > 31 * 1024 * 1024) throw new Error(t("lib-new-agent.attachments_too_large_start"));
    const headers = launch.todoId ? itemHeaders(launch.todoManager) : undefined;
    const target = {
      todo_id: launch.todoId, todo_action_revision: launch.todoRevision,
      machine_id: launch.machineId, cwd: launch.cwd, create_dir: launch.createDir || undefined, workspace_id: launch.workspaceId || undefined,
      desktop_project_id: launch.desktopProjectId || undefined,
      launcher: launch.launcher || undefined, agent_type: launch.agentType,
      model: launch.model || undefined,
      speed: launch.speed,
      ...(launch.contextPolicy && { context_policy: launch.contextPolicy }),
      launcher_default_effort: launch.launcherDefaultEffort,
      permission_mode: launch.permissionMode || undefined,
    };
    const prepareOutgoing = async () => {
      if (launch.outgoing) return launch.outgoing;
      update({ phase: "uploading" });
      const paths: string[] = [];
      const files: AttachedFile[] = [];
      const images: { mime: string; data: string }[] = [];
      // the pictures go scaled down as in a chat's box, held to the hub's limits (#12973); the ones past them, and any
      // the page cannot read, go to the computer as files with the others
      const limits = imageLimitsFor(launch.agentType && agentId(launch.agentType));
      const spilled = { count: 0, bytes: 0 };
      for (const att of launch.attachments) {
        let image: { mime: string; data: string } | null = null;
        if (att.mime.startsWith("image/") && images.length >= limits.per_message) spilled.count++;
        else if (att.mime.startsWith("image/") && att.file.size <= MAX_PICTURE_SOURCE) {
          image = att.image ?? await (await import("./image-scale")).fitPicture(att.file, limits);
          if (image && pictureRoom(images.map((i) => i.data.length), image.data.length, limits) !== "ok") {
            image = null;
            spilled.bytes++;
          }
        }
        if (image) {
          images.push(image);
        } else {
          let path = launch.uploaded[att.id];
          if (!path) {
            // kept with the chat's pictures, as a file sent later is; an older hub only has the temp directory
            const dest = getState().features.includes("upload_attachment") ? "attachment" : undefined;
            path = await sendFile(launch.machineId, att.file, { name: att.name, dest, signal: controller.signal });
            update({ uploaded: { ...launch.uploaded, [att.id]: path } });
          }
          if (att.fileTag) files.push({ kind: "file", path, name: att.name, size: att.file.size });
          else paths.push(quotePath(path));
        }
      }
      if (spilled.count) toast(t("chat-composer.images_as_files", { max: limits.per_message, count: spilled.count }));
      if (spilled.bytes) toast(t("chat-composer.images_bytes_as_files", { count: spilled.bytes }));
      const outgoing = { text: withFiles([launch.text, ...paths].filter(Boolean).join("\n"), files), images };
      update({ outgoing });
      return outgoing;
    };
    if (!launch.session) {
      const create = async (): Promise<Session> => {
        if (!launch.inlinePrompt) {
          try {
            const r = await launchOp<{ session: Session }>("/sessions", launch.startOpId, controller.signal, {
              ...target, effort: launch.effort || undefined, async: true,
              ultracode: launch.ultracode === true ? true : undefined, name_hint: launch.nameHint ?? (launch.text || undefined),
            }, headers);
            return r.session;
          } catch (e) {
            if (promptRefusal(e) !== "legacy") throw e;
            update({ inlinePrompt: "legacy" });
          }
        }
        const out = launch.attachments.length ? await prepareOutgoing() : { text: launch.text, images: [] };
        if (!getState().launches[id]) controller.abort();
        controller.signal.throwIfAborted();
        update({ phase: "creating" });
        const legacy = launch.inlinePrompt === "legacy";
        try {
          const r = await launchOp<{ session: Session }>("/sessions", launch.startPromptOpId, controller.signal, {
            ...target, name_hint: launch.nameHint, prompt: out.text || undefined, images: out.images.length ? out.images : undefined,
            ...(!legacy && { async: true, effort: launch.effort || undefined }),
          }, headers);
          update({ outgoing: { text: "", images: [] } });
          return r.session;
        } catch (e) {
          if (!out.text && !out.images.length && promptRefusal(e)) throw new Error(t("lib-new-agent.launcher_needs_text"));
          throw e;
        }
      };
      const session = await create();
      if (!getState().launches[id]) return;
      update({ session, ...(hasFirstTurn ? { handoffAt: Date.now() } : {}) });
      upsertSession(session);
      const local = { name: "session" as const, mid: launch.machineId, sid: launch.id };
      if (session.starting && location.pathname === href(local)) navigate({ ...local, sid: session.session_id }, true);
    }
    await prepareOutgoing();
    if (!getState().launches[id]) return;
    controller.signal.throwIfAborted();
    const out = launch.outgoing!;
    if (out.text || out.images.length) {
      update({ phase: "sending", promptSentAt: launch.promptSentAt ?? Date.now() });
      const payload = { ...out, client_msg_id: launch.messageId, clear_draft: clearDraft };
      if (new TextEncoder().encode(JSON.stringify(payload)).byteLength > 32 * 1024 * 1024) throw new Error(t("lib-new-agent.attachments_too_large_retry"));
      await launchOp(`${sessionPath(launch.machineId, launch.session!.session_id)}/messages`, launch.messageId, controller.signal, payload);
    }
    releaseAttachments(launch.attachments);
    update({ phase: "ready", attachments: [], ...(hasFirstTurn ? { handoffAt: Date.now() } : {}) });
    const local = { name: "session" as const, mid: launch.machineId, sid: launch.id };
    if (location.pathname === href(local)) navigate({ ...local, sid: launch.session!.session_id }, true);
  } catch (e) {
    const phase: AgentLaunch["phase"] = getState().launches[id]?.phase ?? "failed";
    const sending = phase === "sending";
    const creating = phase === "creating";
    // Native creation succeeded before import or first-message delivery failed. Keep its identity so Retry can only
    // send to this session; another session.start would create a second native conversation.
    const partial = creating && e instanceof ApiError && e.body.created === true && typeof e.body.session_id === "string" && e.body.session_id.trim() ? e.body : undefined;
    if (partial) {
      const recovered = partial.session && typeof partial.session === "object" ? partial.session as Partial<Session> : {};
      update({ session: { title: launch.text.split("\n")[0] || t("startingagent.title"), cwd: launch.cwd, status: "unknown", ...recovered,
        machine_id: launch.machineId, session_id: partial.session_id as string } });
      upsertSession(launch.session!);
    }
    // no answer: the same op id on Retry finds out whether the hub had it, so nothing starts or sends twice
    const gap = isTransient(e) || isAbort(e);
    // the hub answered that it doesn't know, and its receipt would say so again: going on takes new ids and the person's word
    const uncertain = partial ? Boolean((launch.text || launch.attachments.length) && partial.first_message_delivered !== "none")
      : (creating || sending) && !gap && e instanceof ApiError && (e.body.delivered === "unknown" || e.body.delivered === "yes" || e.body.created === true || (e.status >= 500 && e.body.delivered !== "none"));
    // the hub won't start it with ultracode here (an old node, a CLI or engine that can't take it): asking again would
    // get the same answer, so "Retry" starts it without, and the card says so (#3428)
    const noUltracode = creating && launch.ultracode === true && ultracodeRefused(e);
    update({ phase: "failed", handoffAt: undefined, uncertain, repeatOnly: creating && gap, ...(gap || uncertain ? {} : nextAttempt(launch)),
      ...(noUltracode ? { ultracode: undefined } : {}),
      error: noUltracode ? t("ultracode.start_refused", { error: ultracodeErrorText(e) }) : t(creating ? "lib-new-agent.start_failed" : sending ? "lib-new-agent.first_message_failed" : "lib-new-agent.attachments_failed", { error: creating ? contextError(e) : errorText(e) }),
      clearable: e instanceof ApiError && e.code === "input_draft" && typeof e.body.clearable === "string" ? e.body.clearable : undefined,
      draft: e instanceof ApiError && e.code === "input_draft" ? String(e.body.draft ?? "") : undefined,
      shellWaiting: e instanceof ApiError && e.code === "shell_waiting" ? e.body : undefined,
    });
    if (launch.session?.starting) {
      const real = { name: "session" as const, mid: launch.machineId, sid: launch.session.session_id };
      if (location.pathname === href(real)) navigate({ ...real, sid: launch.id }, true);
    }
  } finally {
    clearTimeout(deadline);
  }
}
