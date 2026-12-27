import { useEffect, useState } from "react";
import { contextOptions, contextPolicy, contextProblem, type ContextDraft } from "../../lib/context-policy";
import type { LauncherModels } from "../../lib/launcher-models";
import type { ModelBinding } from "../../lib/model-config";
import { resolvedStartModel } from "../../lib/new-agent-follow";
import type { ModelChoice } from "../../lib/new-agent-panel";
import type { Launcher } from "../../lib/types";

/** Keep edits across model changes for correction, never in a preset or a later start. */
export function useStartContext(open: boolean, choice: ModelChoice, followed: ModelBinding, launcher?: Launcher, list?: LauncherModels | null) {
  const [draft, setDraft] = useState<ContextDraft>({});
  useEffect(() => { if (!open) setDraft({}); }, [open]);
  const id = resolvedStartModel({ model: choice.model, followed, launcher, list }) ?? "";
  const effort = choice.effort || (choice.launcher && list?.supports_start_effort ? undefined : followed.effort);
  const options = contextOptions(list?.models ?? [], id, effort, launcher, followed);
  const policy = contextPolicy(draft);
  return { draft, setDraft, options, problem: contextProblem(draft, options), policy: Object.keys(policy).length ? policy : undefined };
}
