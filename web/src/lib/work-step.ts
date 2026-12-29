import { itemFacets } from "./turn-upcast";
import type { Step } from "./timeline-types";
import type { ArtifactFacet } from "./turn-model-wire";
import { workOperation, type WorkOperation } from "./work-operation";
import type { Todo, ToolStep } from "./work-groups";

type PlanCard = { id: string; todos: Todo[] };

interface StepPresentationOptions {
  agentPlan?: PlanCard;
  trace?: boolean;
  workflowCalls?: { known: ReadonlySet<string> };
}

export type StepPresentation =
  | Exclude<Step, { kind: "tool" | "work_feed" }>
  | { kind: "agent_plan"; plan: PlanCard }
  | { kind: "work_operation"; operation: WorkOperation; stepId: string }
  | { kind: "artifact"; step: ToolStep; artifact: ArtifactFacet }
  | { kind: "subagent"; step: ToolStep }
  | { kind: "workflow"; step: ToolStep }
  | { kind: "action"; step: ToolStep };

export function presentWorkStep(step: Step, { agentPlan, trace, workflowCalls }: StepPresentationOptions): StepPresentation {
  if (agentPlan && step.id === agentPlan.id) return { kind: "agent_plan", plan: agentPlan };
  const operation = workOperation(step);
  if (operation) return { kind: "work_operation", operation, stepId: step.id };
  if (step.kind === "work_feed") throw new Error("Work feed requires a work operation");
  if (step.kind !== "tool") return step;
  if (trace) return { kind: "action", step };

  const artifact = step.result?.facets?.artifact;
  if (artifact) return { kind: "artifact", step, artifact };
  if (step.use.facets?.subagent || step.child?.event === "started" || itemFacets(step.use).tool?.kind === "agent") return { kind: "subagent", step };
  if (itemFacets(step.use).tool?.kind === "workflow") {
    return step.use.tool_use_id && workflowCalls?.known.has(step.use.tool_use_id)
      ? { kind: "workflow", step }
      : { kind: "action", step };
  }
  // A historical plan call without an exchange-level checklist is still shown as a standalone action.
  return { kind: "action", step };
}
