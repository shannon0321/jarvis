import { useEffect, useRef, useState } from "react";
import {
  cleanSetup, configSpeed, engineSetup, modelKey, shownEffort,
  type EngineChoice, type PanelConfig, type PanelOverride, type PanelRow,
} from "../../lib/model-panel";
import type { ModelPanelProps } from "./ModelPanel";
import type { usePanelStore } from "./store";

const STAR_FLASH_MS = 700;

type ActionProps = Pick<ModelPanelProps, "onPick" | "onApplyCurrent" | "onClose">;
type SavedSetups = Pick<ReturnType<typeof usePanelStore>,
  "pushRecent" | "addFavorite" | "removeFavorite" | "updateFavorite" | "setOverride" | "resetOverride">;

export function useModelActions(
  { onPick, onApplyCurrent, onClose }: ActionProps,
  store: SavedSetups,
  columns: boolean,
  { starting, pending }: Pick<ModelPanelProps["state"], "starting" | "pending">,
  selectRow: (key: string) => void,
) {
  const live = Boolean(onApplyCurrent);
  const [picking, setPicking] = useState(false);
  const [applying, setApplying] = useState<{ key: string; patch: PanelOverride } | null>(null);
  const [flash, setFlash] = useState("");
  const mounted = useRef(true);
  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);

  useEffect(() => {
    if (!flash) return;
    const timer = setTimeout(() => setFlash(""), STAR_FLASH_MS);
    return () => clearTimeout(timer);
  }, [flash]);

  // Compact picks record Recent on success. The wide panel records the final setup when it closes.
  const lastApplied = useRef<PanelConfig | null>(null);
  const pushRecent = useRef(store.pushRecent);
  pushRecent.current = store.pushRecent;
  useEffect(
    () => () => {
      if (lastApplied.current) pushRecent.current(lastApplied.current);
    },
    [],
  );
  const recordApplied = (setup: PanelConfig) => {
    if (columns && mounted.current) lastApplied.current = setup;
    else store.pushRecent(setup);
  };
  const apply = async (run: () => boolean | Promise<boolean>, setup: PanelConfig | null): Promise<boolean> => {
    if (picking) return false;
    setPicking(true);
    let ok = false;
    try {
      ok = await run();
    } catch {
      ok = false;
    }
    if (ok && setup) recordApplied(setup);
    if (!mounted.current) return ok;
    setPicking(false);
    if (ok && !columns) onClose();
    return ok;
  };
  const pick = (row: PanelRow) => {
    if (columns) selectRow(row.key);
    return apply(() => onPick(row.setup), row.setup);
  };

  const star = (row: PanelRow) => {
    if (row.kind === "favorite" && row.favorite) store.removeFavorite(row.favorite.uid);
    else if (row.kind === "recent" && row.starredUid) store.removeFavorite(row.starredUid);
    else {
      store.addFavorite(row.setup);
      setFlash(row.key);
    }
  };

  const applyLive = onApplyCurrent && (async (row: PanelRow, patch: PanelOverride): Promise<boolean> => {
    setApplying({ key: row.key, patch });
    let ok = false;
    try {
      ok = await onApplyCurrent(patch);
    } catch {
      ok = false;
    }
    if (mounted.current) setApplying(null);
    return ok;
  });

  const edit = async (row: PanelRow, patch: PanelOverride) => {
    if (patch.fast !== undefined) patch = { ...patch, speed: undefined };
    if (row.kind === "favorite" && row.favorite) {
      store.updateFavorite(row.favorite.uid, patch);
      return;
    }
    if (row.kind !== "model") return;
    if (row.current && applyLive) {
      if (!(await applyLive(row, patch))) return;
      if (columns) lastApplied.current = cleanSetup({ ...row.setup, ...patch });
    }
    store.setOverride(row.provider.id, modelKey(row.model), patch);
  };

  const reset = async (row: PanelRow) => {
    if (row.kind !== "model") return;
    if (row.current && applyLive) {
      const patch: PanelOverride = {};
      // These starts use the launcher's default when the request omits effort.
      const nativeDefault = starting && row.provider.nativeStartEffort;
      const d = nativeDefault ? undefined : row.model.defaultEffort;
      if (d && row.setup.effort && row.setup.effort !== d) patch.effort = d;
      // no default known: back to none, the model's own (an Agent not started yet; a running one sends nothing for it)
      else if (!d && row.setup.effort) patch.effort = "";
      if (configSpeed(row.setup) && configSpeed(row.setup) !== "standard") {
        patch.fast = false;
        patch.speed = undefined;
      }
      if (Object.keys(patch).length && !(await applyLive(row, patch))) return;
    }
    store.resetOverride(row.provider.id, modelKey(row.model));
  };

  // The effort control sends a standard setup and remembers the selected effort for the model.
  const chooseLevel = async (row: PanelRow, effort: string) => {
    if (row.current && row.kind === "model" && !(pending && effort === shownEffort(row.setup, row.model))) {
      await edit(row, { effort });
      return;
    }
    const setup = cleanSetup({ ...row.setup, effort });
    selectRow(row.key);
    const ok = await apply(() => onPick(setup), setup);
    if (ok && row.kind === "model") {
      store.setOverride(row.provider.id, modelKey(row.model), { effort });
    }
  };

  const pickEngine = (row: PanelRow, choice: EngineChoice) => {
    const setup = engineSetup(choice, row.setup);
    return apply(() => onPick(setup), setup);
  };
  const pickFollow = (run: NonNullable<ModelPanelProps["follow"]>["onFollow"]) => apply(run, null);

  return {
    live, picking, applying, flash, recordApplied, pick, pickEngine, pickFollow, star, edit, reset, chooseLevel,
  };
}
