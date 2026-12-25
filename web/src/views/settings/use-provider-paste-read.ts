import { useLayoutEffect, useRef, useState, type Dispatch, type SetStateAction } from "react";
import { ApiError, errorText } from "../../lib/api";
import { IMPORT_LINK_FEATURE } from "../../lib/provider-link";
import { answered, type PasteState } from "../../lib/provider-paste";
import { parseProviderPaste } from "../../lib/provider-wizard-api";
import { hubHas, useStore } from "../../lib/store";
import { t } from "../../i18n";
import { PROVIDER_INPUT_IDLE_MS } from "../../lib/providers";

const IMMEDIATE_INPUT = new Set(["insertFromPaste", "insertFromDrop"]);
type ReadState = { type: "idle" | "reading" } | { type: "error"; text: string; retry: boolean };

export function useProviderPasteRead(active: boolean, paste: PasteState, setPaste: Dispatch<SetStateAction<PasteState>>) {
  const [state, setState] = useState<ReadState>({ type: "idle" });
  const request = useRef<AbortController>(null);
  const immediate = useRef(false);
  const linksRead = useStore((s) => hubHas(s.features, IMPORT_LINK_FEATURE, true));
  const linkOld = !!paste.link && !linksRead;

  async function read() {
    request.current?.abort();
    const controller = new AbortController();
    request.current = controller;
    setState({ type: "reading" });
    try {
      const answer = await parseProviderPaste(paste.text, controller.signal);
      if (!controller.signal.aborted) {
        setPaste((current) => answered(current, paste.text, answer));
        setState({ type: "idle" });
      }
    } catch (e) {
      if (controller.signal.aborted) return;
      const old = e instanceof ApiError && e.status === 404;
      const error = errorText(e);
      const text = paste.link
        ? old ? t("settings-providerpaste.link_hub_old") : t("settings-providerpaste.link_read_failed", { error })
        : old ? t("settings-providerpaste.hub_old") : t("settings-providerpaste.read_failed", { error });
      setState({ type: "error", text, retry: !old });
    }
  }

  useLayoutEffect(() => {
    if (!active) return;
    const now = immediate.current || !!paste.link;
    immediate.current = false;
    setState({ type: "idle" });
    if (!paste.text.trim()) {
      setPaste((current) => current.result ? { ...current, result: null, draft: -1, action: null } : current);
      return;
    }
    if (paste.result?.text === paste.text || linkOld) return;
    let timer: ReturnType<typeof setTimeout> | undefined;
    if (now) void read();
    else timer = setTimeout(() => void read(), PROVIDER_INPUT_IDLE_MS);
    return () => {
      clearTimeout(timer);
      request.current?.abort();
    };
  }, [active, paste.text, linkOld]);

  return {
    reading: state.type === "reading",
    error: state.type === "error" ? state : null,
    linkOld,
    retry: read,
    changeText: (text: string, inputType: string) => {
      immediate.current = IMMEDIATE_INPUT.has(inputType);
      setPaste((current) => ({ ...current, text }));
    },
  };
}
