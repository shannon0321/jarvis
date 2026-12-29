// New Agent's model choice (#5104, after Cindy's new-task composer, which the user asked this part of the web to match): the
// chat's own two values under the first message box (chat/ModelPill.tsx). The model opens the
// unified model panel (ui/model-panel) with the chosen computer's launchers as its providers. The user picks a model; the
// launcher and its engine come with it, and the engine's mark stays on the pill and on every row. A "Follow Model
// settings" row on top goes back to the default, and Claude Code's ultracode switch is in the
// chosen model's flyout. The panel's data is lib/new-agent-panel.ts.
import { useCallback, useEffect, useMemo, useRef, useState, useSyncExternalStore, type ReactNode } from "react";
import { modelSpeed } from "../lib/model-speed";
import { t } from "../i18n";
import { errorText } from "../lib/api";
import { checkLauncher, followedBinding, machineLaunchers, type UnavailableLauncher } from "../lib/launcher-models";
import type { ModelBinding } from "../lib/model-config";
import type { PanelConfig } from "../lib/model-panel";
import { SpeedPicker } from "../ui/SpeedPicker";
import { startSpeed, formChoice, newAgentPanel, newAgentPill, type ModelChoice } from "../lib/new-agent-panel";
import { launcherBlock } from "../lib/launcher-health";
import { forgetModel, modelList, readModels, subscribeModelLists, useModelLists, type ModelList } from "../lib/session-models";
import type { Launcher } from "../lib/types";
import { toast } from "../ui/atoms";
import { lazyOverlay } from "../ui/LazyOverlay";

const ModelPanel = lazyOverlay(() => import("../ui/model-panel/ModelPanel").then((m) => m.ModelPanel));
import { StartContext } from "./new-agent/StartContext";
import type { useStartContext } from "./new-agent/use-start-context";
import { LevelMenu } from "./chat/LevelMenu";
import { ModelPill, type SetupPart } from "./chat/ModelPill";

const NO_LIST: ModelList = {};

/** One launcher's list as read, drawn again only when that list changes (the pill and the form need one or two lists,
 *  not the panel's every one); "" for either: nothing. Here rather than in lib/session-models.ts, which the first
 *  screen loads: a list's entry is replaced on every change, so it is its own snapshot. */
export function useModelList(mid: string, launcher: string): ModelList {
  const read = () => {
    if (!mid || !launcher) return NO_LIST;
    const e = modelList(mid, launcher);
    return e.list !== undefined || e.loading || e.error ? e : NO_LIST;
  };
  return useSyncExternalStore(subscribeModelLists, read, () => NO_LIST);
}

export interface NewAgentModelProps {
  mid: string;
  manager?: string;
  launchers: Launcher[];
  /** This computer's launchers are read (the panel opens only then). */
  ready: boolean;
  /** They couldn't be read (#10952): the pill shows its failed state instead of the spinner, and a click reads again. */
  onRetry?: () => void;
  choice: ModelChoice;
  context?: ReturnType<typeof useStartContext>;
  /** The launcher the start runs on: the one picked, else the one Model settings › New agent runs; "": none known. */
  runs: string;
  /** Model settings › New agent as it applies now; null: not followed. */
  configured: ModelBinding | null;
  /** Persona-managed providers left out on this computer, with why (#8109): listed off in the panel. */
  unavailable?: UnavailableLauncher[];
  /** The "Follow Model settings" row; absent without model settings to follow (an older hub). */
  follow?: { active: boolean; detail?: string; warning?: string; label: string };
  /** What the pill says while no launcher is known to run (the model settings run something else, or none is read). */
  fallback: string;
  /** Claude Code's ultracode switch for this start (#3428): in the chosen model's flyout. */
  ultracode?: ReactNode;
  /** The workflow mark on the pill: ultracode is on. */
  ultracodeOn?: boolean;
  onChoice: (choice: ModelChoice) => void;
  onFollow: () => void;
  /** "How to fix" of a launcher that failed its check here (#1643), or of a provider in `unavailable`. */
  onHelp: (launcher: string) => void;
  /** "Configure models": the dialog closes, Settings › Model providers opens. */
  onConfigure: () => void;
}

export function NewAgentModel(props: NewAgentModelProps) {
  const { mid, manager, ready, onRetry, choice, runs, configured, fallback, ultracodeOn } = props;
  const [healthUpdates, setHealthUpdates] = useState(() => new Map<Launcher, Launcher["health"]>());
  const launchers = useMemo(() => props.launchers.map((l) =>
    healthUpdates.has(l) ? { ...l, health: healthUpdates.get(l) } : l,
  ), [props.launchers, healthUpdates]);
  const recheck = async (name: string) => {
    const before = props.launchers.find((l) => l.name === name);
    if (!before) return;
    try {
      const { check } = await checkLauncher(mid, name, manager);
      if (!check.ok) {
        toast(check.error || t("ui-modelpanel.launcher_recent_failure"), "error");
        return;
      }
      const answer = await machineLaunchers(mid, { manager });
      const checked = answer.launchers.find((l) => l.name === name);
      if (checked) setHealthUpdates((old) => new Map(old).set(before, checked.health));
    } catch (err) {
      toast(errorText(err), "error");
    }
  };
  const [opened, setOpened] = useState<{ part: SetupPart; anchor: HTMLElement } | null>(null);
  const close = useCallback(() => setOpened(null), []);
  const press = (part: SetupPart) => (anchor: HTMLElement) => setOpened((now) => now?.part === part ? null : { part, anchor });
  // a different computer closes it (its providers are another computer's)
  const shownMid = useRef(mid);
  useEffect(() => {
    if (shownMid.current !== mid) close();
    shownMid.current = mid;
  }, [mid, close]);
  // the pill follows the one list it names, read once for the name it gives the model and its levels of thinking; the panel, mounted
  // only while open, follows every launcher's
  const list = useModelList(mid, runs);
  useEffect(() => {
    if (ready && mid && runs) void readModels(mid, runs, { first: true });
  }, [ready, mid, runs]);
  const pill = newAgentPill({ launchers, runs, list, choice, configured, fallback });
  // the levels of thinking are those of the row the panel lights
  const { providers: [own], state: { current } } = newAgentPanel({ launchers: launchers.filter((l) => l.name === runs), listOf: () => list, choice, configured, runs });
  const levels = own?.models?.find((m) => m.id === current?.model)?.efforts ?? [];
  // no launchers read: no model to name, only that it failed ("Model loading failed" after the warning)
  return (
    <>
      <ModelPill
        current={onRetry ? { ...pill, model: undefined } : pill}
        loading={!onRetry && (pill.loading || !ready)}
        failed={Boolean(onRetry) || pill.failed}
        open={opened?.part}
        disabled={!ready && !onRetry}
        onModel={onRetry ? () => onRetry() : press("model")}
        onLevel={ready && levels.length > 1 ? press("level") : undefined}
        workflow={ultracodeOn ? {} : undefined}
      />
      {opened && ready && <NewAgentPanel {...props} launchers={launchers} {...opened} onClose={close} onRecheck={recheck} />}
    </>
  );
}

/** The panel, or the levels of thinking alone, while it is open: the computer's launchers with their lists, read again behind the ones shown once per
 *  opening (the one that runs first; not the ones that can't start here, whose rows are off anyway; at most three at a
 *  time, as each may start its agent's CLI on the computer). */
function NewAgentPanel({ mid, launchers, choice, context, runs, configured, unavailable, follow, ultracode, onChoice, onFollow, onHelp, onConfigure, part, anchor, onClose, onRecheck }: NewAgentModelProps & { part: SetupPart; anchor: HTMLElement; onClose: () => void; onRecheck: (id: string) => Promise<void> }) {
  const version = useModelLists();
  const requested = useRef(new Set<string>());
  useEffect(() => {
    for (const l of launchers) {
      if (requested.current.has(l.name) || l.name !== runs && (part === "level" || launcherBlock(l))) continue;
      requested.current.add(l.name);
      void readModels(mid, l.name, { again: true, first: l.name === runs });
    }
  }, [mid, launchers, runs, part]);
  const { providers, state } = useMemo(
    () => newAgentPanel({ launchers, listOf: (name) => modelList(mid, name), choice, configured, runs, unavailable }),
    // eslint-disable-next-line react-hooks/exhaustive-deps -- `version` stands for what was read
    [launchers, mid, choice.launcher, choice.model, choice.effort, choice.speed, configured, runs, unavailable, version],
  );

  const speed = startSpeed(choice, followedBinding(runs, configured), launchers.find((l) => l.name === runs), modelList(mid, runs).list);
  const onPick = async (config: PanelConfig) => {
    const next = formChoice(config);
    if (!next.speed && next.launcher === runs && next.model === choice.model) next.speed = choice.speed;
    onChoice(next);
    return true;
  };
  const onApplyCurrent = async (patch: { effort?: string; fast?: boolean }) => {
    if (patch.effort !== undefined) onChoice({ ...choice, effort: patch.effort });
    return true;
  };
  const setup = { providers, state, scope: "agent" as const, onPick, onApplyCurrent };
  if (part === "level") return <LevelMenu {...setup} anchor={anchor} onClose={onClose} />;
  const onForget = (provider: string, model: string) => {
    if (provider === choice.launcher && model === choice.model) onChoice({ ...choice, model: "" });
    void forgetModel(mid, provider, model).then((error) => error && toast(error, "error"));
  };

  return (
    <ModelPanel
      {...setup}
      anchor={anchor}
      onClose={onClose}
      onReload={(provider) => void readModels(mid, provider, { refresh: true, first: provider === runs })}
      onForget={onForget}
      onRecheck={onRecheck}
      currentSpeed={(speed.speeds?.length ?? 0) > 1 ? (onApplied) => (
        <SpeedPicker speeds={speed.speeds} value={speed.speed} inherited={speed.inherited} onChange={(value) => {
          onChoice({ ...choice, speed: value || undefined });
          onApplied(modelSpeed(value));
        }} />
      ) : undefined}
      header={
        context && (context.options.capability || context.policy || context.options.launcher || context.options.model || context.options.purpose) &&
        <StartContext context={context} />
      }
      currentExtra={ultracode}
      follow={follow && { ...follow, onFollow: () => (onFollow(), true) }}
      engines
      onHelp={(launcher) => {
        onClose();
        onHelp(launcher);
      }}
      onConfigure={onConfigure}
    />
  );
}
