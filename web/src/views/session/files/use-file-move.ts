import { useCallback, useEffect, useRef, useState } from "react";
import { t } from "../../../i18n";
import { isNameTaken, moveEntries, opErrorText, parentOf, type Conflict } from "../../../lib/file-ops";
import { shortPath } from "../../../lib/format";
import { conflictName, type NameAsk } from "./file-name-conflict";
import type { NotifyFileOps } from "./FileOpsNotice";
import type { MutationOwner, OpTarget } from "./use-file-ops-scope";

export interface MoveIntent {
  owner: MutationOwner;
  targets: OpTarget[];
  copy: boolean;
}

type MoveState =
  | { intent: MoveIntent; phase: "pick"; dir: string; failure?: string }
  | { intent: MoveIntent; phase: "write"; dir: string }
  | { intent: MoveIntent; phase: "conflict"; dir: string; name: string };

export function useFileMove(
  owner: MutationOwner,
  isCurrent: (owner: MutationOwner) => boolean,
  copyTo: (owner: MutationOwner, targets: OpTarget[], dir: string) => void,
  onChanged: (dirs: string[]) => void,
  say: NotifyFileOps,
) {
  const [state, setState] = useState<MoveState | null>(null);
  const live = useRef<MoveState | null>(null);
  // Claim transitions before React commits so repeated clicks cannot reissue a write.
  const publish = useCallback((next: MoveState | null) => {
    live.current = next;
    setState(next);
  }, []);

  useEffect(() => {
    if (live.current && live.current.intent.owner !== owner) publish(null);
  }, [owner, publish]);

  const open = useCallback((targets: OpTarget[], copy = false) => {
    if (!targets.length || !isCurrent(owner)) return;
    const intent = { owner, copy, targets: targets.map((target) => ({ ...target })) };
    publish({ intent, phase: "pick", dir: parentOf(targets[0].path) });
  }, [isCurrent, owner, publish]);

  const isActive = useCallback((intent: MoveIntent) => live.current?.intent === intent && isCurrent(intent.owner), [isCurrent]);
  async function move(from: MoveState, dir: string, conflict?: Conflict) {
    const { intent } = from;
    if (live.current !== from || !isActive(intent)) return;
    const { targets, owner: { workspaceOwner } } = intent;
    if (intent.copy) {
      publish(null);
      copyTo(intent.owner, targets, dir);
      return;
    }

    publish({ intent, phase: "write", dir });
    const { mid, cwd, credential } = workspaceOwner;
    try {
      await moveEntries(mid, targets.map((target) => target.path), cwd, dir, conflict, {
        ...credential,
        isAuthContextCurrent: () => isActive(intent),
      });
      if (!isActive(intent)) return;
      publish(null);
      onChanged([...new Set(targets.map((target) => parentOf(target.path))), dir]);
      say(workspaceOwner, t("files-ops.moved", { count: targets.length, dir: shortPath(dir) }), "ok");
    } catch (error) {
      if (!isActive(intent)) return;
      if (isNameTaken(error) && !conflict) {
        publish({ intent, phase: "conflict", dir, name: conflictName(error, targets[0].name) });
      } else {
        publish({ intent, phase: "pick", dir, failure: opErrorText(error) });
      }
    }
  }

  const visible = state?.intent.owner === owner && isCurrent(owner) ? state : null;
  const ask: NameAsk | null = visible?.phase === "conflict" ? {
    name: visible.name,
    dir: visible.dir,
    more: 0,
    answer: (answer) => {
      if (live.current !== visible || !isActive(visible.intent)) return;
      if (answer) void move(visible, visible.dir, answer);
      else publish({ intent: visible.intent, phase: "pick", dir: visible.dir });
    },
  } : null;
  const picker = visible && visible.phase !== "conflict" ? {
    intent: visible.intent,
    initialDir: visible.dir,
    current: () => isActive(visible.intent),
    busy: visible.phase === "write",
    failure: visible.phase === "pick" ? visible.failure ?? "" : "",
    onClose: () => {
      if (visible.phase === "pick" && live.current === visible && isActive(visible.intent)) publish(null);
    },
    onMove: (dir: string) => {
      if (visible.phase === "pick") void move(visible, dir);
    },
  } : null;

  return { open, ask, picker };
}
