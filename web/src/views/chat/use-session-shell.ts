import { useCallback, useRef, useState } from "react";
import { t } from "../../i18n";
import { api, enc, errorText } from "../../lib/api";
import { keepChoice, storedValue } from "../../lib/compatibility";
import type { PanesResponse } from "../../lib/terminals";
import { isPaneAddress } from "../../lib/pane-address";
import { toast } from "../../ui/atoms";

export function useSessionShell(mid: string, sid: string, cwd: string | undefined, workspace: string | undefined) {
  const scope = `${mid}/${sid}`;
  const current = useRef(scope);
  current.current = scope;
  const pending = useRef("");
  const [binding, setBinding] = useState<{ scope: string; terminal: string; open: boolean }>();
  const close = useCallback(() => setBinding((value) => value && { ...value, open: false }), []);
  const toggle = useCallback(async () => {
    if (!cwd || pending.current === scope) return;
    if (binding?.scope === scope && binding.open) {
      close();
      return;
    }
    const key = `persona.session-shell:${scope}`;
    const path = `/machines/${enc(mid)}/panes`;
    pending.current = scope;
    try {
      let terminal = storedValue(key);
      if (terminal && isPaneAddress(terminal)) {
        const panes = await api<PanesResponse>(path);
        if (!panes.hosts.some((host) => host.kind === "herdr" && host.panes.some((pane) => pane.terminal === terminal && !pane.agent))) terminal = null;
      } else terminal = null;
      if (!terminal) {
        terminal = (await api<{ terminal: string }>(path, { method: "POST", json: { kind: "herdr", cwd, workspace_id: workspace } })).terminal;
        keepChoice(key, terminal);
      }
      if (current.current === scope) setBinding({ scope, terminal, open: true });
    } catch (err) {
      if (current.current === scope) toast(t("files-nav.terminal_failed", { error: errorText(err) }), "error");
    } finally {
      if (pending.current === scope) pending.current = "";
    }
  }, [binding, close, cwd, mid, scope, workspace]);
  return { terminal: binding?.scope === scope ? binding.terminal : undefined, open: binding?.scope === scope && binding.open, toggle };
}
