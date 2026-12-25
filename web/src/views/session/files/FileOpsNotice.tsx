import { useCallback, useEffect, useRef, useState } from "react";
import { t } from "../../../i18n";
import { Button, cx, IconButton, type ToastAction } from "../../../ui/atoms";
import { Icon } from "../../../ui/icons";
import type { WorkspaceOwner } from "./use-file-ops-scope";

interface Notice {
  id: number;
  text: string;
  tone: "ok" | "error";
  action?: ToastAction;
}

/** A line at the panel's foot for what was just done ("Moved to trash · Undo"). It goes after a while, held while the
 *  pointer or the focus is on it (WCAG 2.2.1), or with its ×; its button runs and it goes. */
export function FileOpsNotice({ notice, onDone }: { notice: Notice | null; onDone: (id: number) => void }) {
  const [held, setHeld] = useState(false);
  const action = notice?.action;
  useEffect(() => {
    if (!notice || held) return;
    const id = setTimeout(() => onDone(notice.id), notice.action ? 8000 : notice.tone === "error" ? 6000 : 3000);
    return () => clearTimeout(id);
  }, [notice, held, onDone]);
  return (
    <div role="status" aria-live="polite" className="shrink-0">
      {notice && (
        <div
          key={notice.id}
          onMouseEnter={() => setHeld(true)}
          onMouseLeave={() => setHeld(false)}
          onFocus={() => setHeld(true)}
          onBlur={(event) => {
            if (!(event.relatedTarget instanceof Node) || !event.currentTarget.contains(event.relatedTarget)) setHeld(false);
          }}
          className="flex items-center gap-2 border-t border-line bg-inset px-3 py-2 text-[12.5px] text-ink"
          style={{ animation: "fade-in 160ms ease-out both" }}
        >
          <Icon name={notice.tone === "error" ? "warning" : "check"} size={13} className={cx("shrink-0", notice.tone === "error" ? "text-red" : "text-green")} />
          <span className="min-w-0 flex-1 truncate" title={notice.text}>
            {notice.text}
          </span>
          {action && (
            <Button
              tone="quiet"
              onClick={() => {
                action.run();
                onDone(notice.id);
              }}
            >
              {action.label}
            </Button>
          )}
          <IconButton icon="x" label={t("files-ops.dismiss")} onClick={() => onDone(notice.id)} size={24} iconSize={12} />
        </div>
      )}
    </div>
  );
}

export type NotifyFileOps = (owner: WorkspaceOwner, text: string, tone: Notice["tone"], action?: ToastAction) => void;

export function useFileOpsNotice(workspace: WorkspaceOwner, isCurrent: (owner: WorkspaceOwner) => boolean) {
  const [notice, setNotice] = useState<(Notice & { owner: WorkspaceOwner }) | null>(null);
  const nextId = useRef(0);
  const say = useCallback<NotifyFileOps>((owner, text, tone, action) => {
    if (isCurrent(owner)) setNotice({ owner, id: ++nextId.current, text, tone, action });
  }, [isCurrent]);
  // the same one each time: another would start the notice's time again whenever the panel draws
  const dismiss = useCallback((id: number) => setNotice((value) => value?.id === id ? null : value), []);
  useEffect(() => setNotice((value) => value?.owner === workspace ? value : null), [workspace]);

  return {
    notice: notice?.owner === workspace && isCurrent(workspace) ? notice : null,
    say,
    dismiss,
  };
}
