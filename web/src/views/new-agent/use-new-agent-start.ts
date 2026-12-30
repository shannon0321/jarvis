import { useEffect, useRef } from "react";
import { t } from "../../i18n";
import { agentId } from "../../lib/agent-kind";
import { credentialOwner } from "../../lib/api";
import { keepChoice } from "../../lib/compatibility";
import { startPicks } from "../../lib/launcher-models";
import { defaultManager } from "../../lib/manager-choice";
import { launchAgent, type NewAgentPreset } from "../../lib/new-agent";
import { resolvedStartModel } from "../../lib/new-agent-follow";
import { whenStarted } from "../../lib/new-agent-started";
import { rememberSetup, setupTime } from "../../lib/recent-setups";
import { getState } from "../../lib/store";
import type { ProjectDocumentSnapshot } from "../NewAgentProjectDocument";
import type { useDesktopDestination, useNewAgentDestination } from "./use-new-agent-destination";
import { launchDraft, type useNewAgentDraft } from "./use-new-agent-draft";
import type { useNewAgentModel } from "./use-new-agent-model";

type StartForm = {
  destination: Pick<ReturnType<typeof useNewAgentDestination>, "mid" | "manager" | "credential" | "targetOnline" | "workspace" | "workspaceCurrent">;
  desktop: Pick<ReturnType<typeof useDesktopDestination>, "createDir" | "directory" | "desktopProjectId" | "placeable">;
  model: Pick<ReturnType<typeof useNewAgentModel>,
    "choice" | "speed" | "context" | "mode" | "catalog" | "entry" | "launcher" | "agent" | "desktopStart" | "startOptions" | "behavior"
    | "presetUnavailable" | "permissionMode" | "ultracode" | "ultracodeShown" | "ultracodeBlocked">;
  draft: Parameters<typeof launchDraft>[0] & Pick<ReturnType<typeof useNewAgentDraft>, "clear" | "attachDocument" | "removeDocument">;
  preset?: NewAgentPreset | null;
};

function rememberStart(
  mid: string,
  directory: string,
  { choice, catalog, mode, agent, behavior, permissionMode }: StartForm["model"],
  picks: ReturnType<typeof startPicks> & { speed?: string },
) {
  if (directory) keepChoice(`new.cwd.${mid}`, directory);
  if (choice.launcher && !catalog.unified) keepChoice(`new.launcher.${mid}`, choice.launcher);
  if (behavior.savesMode) keepChoice(`new.mode.${mid}`, mode || null);
  rememberSetup({
    machine: mid, cwd: directory, launcher: choice.launcher, model: picks.model ?? "", agent_type: agent,
    speed: picks.speed, mode: behavior.savesMode ? permissionMode : "", effort: behavior.savesEffort ? (picks.effort ?? "") : "", at: setupTime(),
  });
}

function submitLaunch({ destination, desktop, model, draft, preset }: StartForm) {
  const { mid, workspace } = destination;
  const { choice, startOptions, desktopStart, launcher, agent, behavior, permissionMode } = model;
  const picks = startPicks({ ...startOptions, model: choice.model, effort: choice.effort });
  const { speed } = model.speed;
  rememberStart(mid, desktop.directory, model, { ...picks, speed });
  const ultracode = model.ultracodeShown && !model.ultracodeBlocked && model.ultracode ? true : undefined;
  const defaultEffort = Boolean(startOptions.list?.supports_start_effort) && Boolean(choice.launcher) && !picks.effort;
  const id = launchAgent({
    machineId: mid, cwd: workspace?.cwd ?? desktop.directory, createDir: !workspace && desktop.createDir ? true : undefined, workspaceId: desktopStart ? undefined : workspace?.workspaceId,
    desktopProjectId: desktop.desktopProjectId, launcher: draft.projectDocument || desktopStart ? launcher : choice.launcher, ...picks,
    contextPolicy: model.context.policy, speed,
    launcherDefaultEffort: defaultEffort || undefined, permissionMode: permissionMode || undefined, ultracode,
    ...(behavior.inline ? { launcher, agentType: agent, inlinePrompt: true } : undefined), // the launcher shown, whose CLI it names
    displayLauncher: launcher || undefined, displayEngine: launcher ? agentId(agent) : undefined,
    displayModel: resolvedStartModel({ model: picks.model, followed: startOptions.followed, launcher: startOptions.launcher, list: startOptions.list }),
    ...launchDraft(draft),
    todoId: preset?.todoId, todoRevision: preset?.todoRevision, todoManager: preset?.todoManager,
  });
  if (preset?.onStarted) whenStarted(id, preset.onStarted);
  draft.clear();
}

export function useNewAgentStart(open: boolean, onClose: () => void, form: StartForm) {
  const { destination, desktop, model, draft } = form;
  const { mid, manager, credential, targetOnline, workspace, workspaceCurrent } = destination;
  const { projectDocument } = draft;
  const submitted = useRef(false);
  useEffect(() => {
    if (open) submitted.current = false;
  }, [open]);

  // An explicit launcher family must agree with the catalog. Older entries can use the inferred family.
  const documentAgent = model.entry?.agent_type || model.entry?.agent || model.agent;
  const documentScope = targetOnline && model.entry && !model.catalog.loading && !workspace && !model.desktopStart
    && documentAgent === model.agent && model.behavior.projectDocument
    ? JSON.stringify([credential, manager, mid, model.launcher, model.agent]) : null;
  let documentBlocked: string | null = null;
  if (projectDocument && (projectDocument.owner !== credential || projectDocument.manager !== manager)) {
    documentBlocked = t("newagent.project_document_changed_connection");
  } else if (projectDocument && !documentScope) {
    documentBlocked = t("newagent.project_document_unsupported");
  }

  const hasFirst = draft.prompt.trim() || draft.attachments.length || projectDocument || draft.forwards.length;
  const canStart = !model.catalog.loading && !model.speed.blocked && !model.presetUnavailable && workspaceCurrent && targetOnline && desktop.placeable
    && !documentBlocked && !model.context.problem && (!model.behavior.needsFirst || Boolean(hasFirst));

  const dismiss = () => {
    submitted.current = true;
    draft.removeDocument();
    onClose();
  };

  const start = () => {
    if (!open || submitted.current || !canStart) return;
    // Check ownership again at admission because a store change can precede the next render.
    const target = getState().machines.find((machine) => machine.id === mid);
    if (!target?.online || manager !== (target.manager || defaultManager())) return;
    const owner = credentialOwner();
    if (projectDocument && (projectDocument.owner !== owner || projectDocument.manager !== manager)) return;
    if (workspace && (workspace.owner !== owner || workspace.manager !== manager)) return;
    submitted.current = true;
    submitLaunch(form);
    dismiss();
  };

  const attachDocument = (snapshot: ProjectDocumentSnapshot) => {
    if (!open || !documentScope || submitted.current || credential !== credentialOwner()) return false;
    draft.attachDocument({ snapshot, owner: credential, manager });
    return true;
  };

  const removeDocument = () => {
    if (submitted.current) return false;
    draft.removeDocument();
    return true;
  };

  return { canStart, start, dismiss, documentScope, documentBlocked, attachDocument, removeDocument };
}
