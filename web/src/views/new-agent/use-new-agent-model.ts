import { useEffect, useMemo, useRef, useState } from "react";
import { storedValue } from "../../lib/compatibility";
import { desktopLauncherSource, startsInDesktopApp } from "../../lib/desktop-start";
import { launcherStartBehavior } from "../../lib/harness-capabilities";
import { initialLauncher } from "../../lib/launcher-health";
import { runtimeLauncher } from "../../lib/launcher-list";
import {
  cliEfforts, effortChoices, fitEffort, followedBinding, launcherAgent, pickerLauncher,
} from "../../lib/launcher-models";
import type { NewAgentPreset } from "../../lib/new-agent";
import { choiceCarries, startSpeed, type ModelChoice } from "../../lib/new-agent-panel";
import { launcherTitle } from "../../lib/provider-names";
import {
  loadRecentSetups, machineModel, presetHolds, presetKey, recentPresets, type RecentSetup,
} from "../../lib/recent-setups";
import { startModes } from "../../lib/session-actions";
import { readModels } from "../../lib/session-models";
import { startBlocked, ultracodeStartOffered } from "../../lib/ultracode";
import type { Machine } from "../../lib/types";
import { useModelList } from "../NewAgentModel";
import { useStartContext } from "./use-start-context";
import { useNewAgentLaunchers, type LaunchCatalog } from "./use-new-agent-launchers";

const followChoice: ModelChoice = { launcher: "", model: "", effort: "" };

function savedChoice(mid: string, { launchers, configured }: LaunchCatalog, setup?: RecentSetup) {
  const own = setup && (setup.launcher ? launchers.some((l) => l.name === setup.launcher) : configured !== null);
  const launcher = own ? setup.launcher : configured !== null ? "" : initialLauncher(storedValue(`new.launcher.${mid}`), launchers);
  const runs = pickerLauncher(launcher, followedBinding(launcher, configured));
  const model = !runs ? "" : own ? setup.model : launcher ? machineModel(loadRecentSetups(), mid, launcher) : "";
  return { launcher, model };
}

type ModelTarget = { mid: string; machine?: Machine; purposeManager?: string; preset?: NewAgentPreset | null };

function useModelSelection(open: boolean, { mid, machine, purposeManager, preset }: ModelTarget) {
  const [choice, setChoice] = useState(followChoice);
  const [mode, setMode] = useState("");
  const [providerMode, setProviderMode] = useState("");
  const [ultracode, setUltracode] = useState(false);
  const [helpFor, setHelpFor] = useState("");
  const [dropped, setDropped] = useState<{ name: string; computer: string } | null>(null);
  const [recents, setRecents] = useState(loadRecentSetups);
  const [selectedPreset, setSelectedPreset] = useState("");
  const shownMid = useRef("");
  const touched = useRef(false);
  const carrying = useRef<ModelChoice | null>(null);

  useEffect(() => {
    if (!open) {
      shownMid.current = "";
      touched.current = false;
      carrying.current = null;
      return;
    }
    setChoice((previous) => ({ ...previous, speed: undefined, effort: "" }));
    setProviderMode("");
    setDropped(null);
    setRecents(loadRecentSetups());
    setSelectedPreset("");
    setUltracode(false);
  }, [open]);

  const catalog = useNewAgentLaunchers(open, mid, purposeManager, () => {
    const before = shownMid.current;
    shownMid.current = mid;
    const carry = before && before !== mid ? (carrying.current ?? (touched.current ? choice : null)) : null;
    carrying.current = carry;
    touched.current = false;
    setHelpFor("");
    setDropped(null);
    setChoice((previous) => ({ ...previous, launcher: "", model: "" }));
    setMode(storedValue(`new.mode.${mid}`) ?? "");
    return (result) => {
      carrying.current = null;
      if (carry && (carry.launcher || result.configured !== null) && choiceCarries(carry, result.launchers)) {
        touched.current = true;
        setChoice(carry.launcher ? carry : followChoice);
        return;
      }

      if (carry?.launcher) {
        setDropped({
          name: launcherTitle(carry.launcher, [...result.launchers, ...catalog.providerNames]),
          computer: machine?.name ?? mid,
        });
      }
      const expectedSource = desktopLauncherSource(preset?.launcher);
      if (!carry && !touched.current && preset?.machineId === mid && preset.launcher
        && result.launchers.some((l) => l.name === preset.launcher && (!expectedSource || l.source === expectedSource))) {
        setChoice({ launcher: preset.launcher, model: "", effort: "" });
        return;
      }
      const restored = savedChoice(mid, result);
      setChoice((previous) => ({ ...restored, effort: carry?.launcher ? "" : previous.effort }));
    };
  });

  const pickModel = (picked: ModelChoice) => {
    touched.current = true;
    carrying.current = null;
    setHelpFor("");
    setDropped(null);
    setChoice(picked);
  };

  const presets = useMemo(
    () => (catalog.ready ? recentPresets(recents, mid, (s) => s.launcher ? catalog.launchers.some((l) => l.name === s.launcher) : catalog.unified) : []),
    [catalog.ready, recents, mid, catalog.launchers, catalog.unified],
  );
  const selected = presets.find((s) => presetKey(s) === selectedPreset);
  const pickedPreset = selected && presetHolds(selected, { ...choice, mode }) ? selectedPreset : "";
  const pickPreset = (setup: RecentSetup) => {
    setSelectedPreset(presetKey(setup));
    const behavior = launcherStartBehavior(setup.agent_type);
    if (behavior.savesMode) setMode(setup.mode);
    pickModel({ ...savedChoice(mid, catalog, setup), speed: setup.speed, effort: behavior.savesEffort ? setup.effort : "" });
  };

  const presetSource = desktopLauncherSource(preset?.launcher);
  const presetUnavailable = Boolean(presetSource && preset?.machineId === mid && !catalog.loading && !touched.current
    && !catalog.launchers.some((l) => l.name === preset.launcher && l.source === presetSource));

  return {
    catalog, choice, setChoice, pickModel, presets, pickedPreset, pickPreset, presetUnavailable,
    mode, setMode, providerMode, setProviderMode, ultracode, setUltracode, helpFor, setHelpFor, dropped,
  };
}

function useStartModelList(open: boolean, mid: string, launcher: string) {
  const readThisOpening = useRef(new Set<string>());
  useEffect(() => {
    if (!open) {
      readThisOpening.current.clear();
      return;
    }
    if (!mid || !launcher) return;
    const key = JSON.stringify([mid, launcher]);
    void readModels(mid, launcher, { again: !readThisOpening.current.has(key), first: true });
    readThisOpening.current.add(key);
  }, [open, mid, launcher]);
  return useModelList(open ? mid : "", launcher);
}

export function useNewAgentModel(open: boolean, target: ModelTarget, features: string[]) {
  const { setChoice, providerMode, setMode, setProviderMode, ...selection } = useModelSelection(open, target);
  const { catalog, choice, mode } = selection;
  const followed = followedBinding(choice.launcher, catalog.configured);
  const launcher = catalog.ready ? pickerLauncher(choice.launcher, followed) : "";
  const entry = catalog.launchers.find((l) => l.name === launcher);
  const models = useStartModelList(open, target.mid, launcher);
  const agent = launcherAgent(launcher, catalog.launchers, models.list);

  useEffect(() => {
    if (models.list === null) setChoice((previous) => ({ ...previous, model: "" }));
  }, [models.list, setChoice]);

  const desktopStart = startsInDesktopApp(entry);
  const behavior = launcherStartBehavior(agent, entry);
  const efforts = effortChoices(models.list, choice.model, followed, cliEfforts(agent, entry));
  const effortsKey = efforts.join(" ");
  const checkingEffort = behavior.waitsForEfforts && models.list === undefined && !models.error;
  useEffect(() => {
    if (checkingEffort) return;
    setChoice((previous) => {
      const effort = fitEffort(previous.effort, effortsKey ? effortsKey.split(" ") : []);
      return effort === previous.effort ? previous : { ...previous, effort };
    });
  }, [checkingEffort, effortsKey, setChoice]);

  const context = useStartContext(open, choice, followed, entry, models.list);
  const modes = startModes(agent, entry);
  // Claude Code's mode is remembered for the computer; another CLI's is picked for this start only (#8261).
  const picked = behavior.savesMode ? mode : providerMode;
  const permissionMode = modes.options.some((m) => m.id === picked) ? picked : modes.initial;

  const machine = target.machine?.online ? target.machine : undefined;
  const workflow = machine?.ultracode_start;
  const ultracodeShown = !catalog.loading && efforts.length > 0 && !runtimeLauncher({ source: entry?.source ?? "" }) &&
    ultracodeStartOffered(features, agent, workflow);
  const ultracodeBlocked = ultracodeShown ? startBlocked(machine?.claude_version, workflow) : "";

  return {
    ...selection, models, launcher, entry, agent, desktopStart, behavior, context,
    speed: startSpeed(choice, followed, entry, models.list),
    startOptions: { agent, list: models.list, followed, launcher: entry },
    modes, pickMode: behavior.savesMode ? setMode : setProviderMode, permissionMode, ultracodeShown, ultracodeBlocked,
  };
}
