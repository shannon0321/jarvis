import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { createRoot } from "react-dom/client";
import { formatDate, t } from "../../i18n";
import { ApiError, credentialOwner, subscribeCredentialOwner } from "../../lib/api";
import { decideConnection } from "../../lib/connection-approval";
import { onManagerChoice, useShownManager } from "../../lib/manager-choice";
import { useRoute } from "../../lib/router";
import { useStore } from "../../lib/store";
import type { Interaction } from "../../lib/types";
import { Button, copyText, Dialog } from "../../ui/atoms";
import { useChatCardTapGuard } from "./card-tap-guard";
import { InteractionCardFrame } from "./InteractionCardFrame";
import { useCardKeys } from "./use-card-keys";

const actions = ["register", "discover", "direct", "standard", "pause", "resume", "test", "rotate", "revoke", "trust"];
const zone = (value: string) => t(value === "paired" ? "connections.paired" : "connections.external");

export function ConnectionApproval({ ix }: { ix: Interaction }) {
  const keys = useCardKeys();
  const guard = useChatCardTapGuard(ix);
  const manager = useShownManager();
  const ready = useStore((s) => s.conn === "online");
  const [choice, choose] = useState("");
  const [sent, setSent] = useState(false);
  const [expired, expire] = useState(false);
  const deadline = Date.parse(ix.expires_at ?? "");
  useEffect(() => {
    const timer = window.setTimeout(() => expire(true), deadline - Date.now());
    return () => clearTimeout(timer);
  }, [deadline]);
  const c = ix.connection;
  if (!c || !actions.includes(c.action) || ix.tool_name !== "connection_approval" || ix.kind !== "permission" ||
    !c.peer || !c.manager || !c.issuer || !c.operation || !c.digest || !["paired", "external"].includes(c.trust) ||
    (ix.manager && ix.manager !== c.manager) || c.manager !== manager) return <p role="alert">{t("connections.unavailable")}</p>;
  const pull = c.binding === "reverse-pull-lease";
  const review = c.action === "discover";
  const disabled = sent || expired || !ready || !Number.isFinite(deadline);
  function submit(allow: boolean) {
    if (disabled || Date.now() >= deadline) return;
    setSent(true);
    openDecision(ix, allow, allow && choice ? choice : ix.connection!.digest);
  }
  return <InteractionCardFrame title={t("connections.title", { name: c.name })} kicker={t("connections.kicker")}
    cardKeys={keys} tapGuard={guard} busy={sent} footer={<>
      <Button tone="quiet" className="min-h-11" disabled={disabled} onClick={() => submit(false)}>{t("connections.cancel")}</Button>
      <Button testId="connection-confirm" className="min-h-11" tone={c.action === "revoke" ? "danger" : "primary"}
        disabled={disabled || (c.credential === "choice" && !choice)} onClick={() => submit(true)}>
        {t(`connections.action_${c.action}`)}
      </Button>
    </>}>
    <div data-connection-approval className="flex min-w-0 flex-col gap-2 text-meta leading-relaxed text-ink">
      <p>{t(pull ? "connections.pull" : review ? "connections.read" : "connections.push")}</p>
      <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-4 gap-y-1 rounded-control bg-inset px-3 py-2">
        <dt className="text-ink-2">{t("connections.target")}</dt>
        <dd className="break-all font-medium"><bdi>{c.endpoint || c.destination || c.peer}</bdi></dd>
        {c.endpoint && c.destination && <><dt className="text-ink-2">{t("connections.source")}</dt><dd className="break-all"><bdi>{c.destination}</bdi></dd></>}
        {c.signature && <><dt className="text-ink-2">{t("connections.signature")}</dt><dd>{t(c.signature === "verified" ? "connections.signed" : "connections.unsigned")}</dd></>}
        <dt className="text-ink-2">{t("connections.owner")}</dt>
        <dd>{c.previous_trust && c.previous_trust !== c.trust && <>{zone(c.previous_trust)} → </>}{zone(c.trust)}</dd>
        {c.credential && <><dt className="text-ink-2">{t("connections.access")}</dt>
          <dd>{t(c.credential === "new" ? "connections.new" : c.credential === "choice" ? "connections.choose" : "connections.reuse")}</dd></>}
      </dl>
      {c.choices?.map((v) => <label key={v.digest} className="flex min-h-11 cursor-pointer items-center gap-2">
        <input type="radio" name={ix.id} checked={choice === v.digest} onChange={() => choose(v.digest)} />
        {t("connections.candidate", { hint: v.hint, date: formatDate(v.created, { dateStyle: "medium", timeStyle: "short" }) })}
      </label>)}
      {c.open > 0 && <p>{t("connections.work", { total: c.open })}</p>}
      <p className="text-ink-2">{t(c.action === "revoke" ? "connections.revoke" : c.action === "pause" ? "connections.pause" :
        c.action === "rotate" ? "connections.rotate" : c.action === "trust" ? "connections.trust" : "connections.no_task")}</p>
      {(expired || !ready || sent) && <p role="status">{t(expired ? "connections.expired" : sent ? "connections.submitted" : "connections.unavailable")}</p>}
    </div>
  </InteractionCardFrame>;
}

// An interaction is removed by the server as soon as it is claimed. Keep the handoff outside that
// tree and the chat store. Its only copy of the secret lives in a closure, never in DOM attributes.
function openDecision(ix: Interaction, allow: boolean, action: string) {
  const container = document.body.appendChild(document.createElement("div"));
  const root = createRoot(container);
  const controller = new AbortController();
  const { signal } = controller;
  const path = location.pathname + location.search;
  let secret = "";
  function close() {
    if (signal.aborted) return;
    secret = "";
    controller.abort();
    stopAuth();
    stopManager();
    clearTimeout(timer);
    root.unmount();
    container.remove();
  }
  credentialOwner();
  const stopAuth = subscribeCredentialOwner(close);
  const stopManager = onManagerChoice(close);
  const timer = window.setTimeout(close, 60_000);
  window.addEventListener("pagehide", close, { signal });
  document.addEventListener("visibilitychange", () => { if (document.hidden) close(); }, { signal });
  const copy = async () => {
    if (!secret || !await copyText(secret)) return false;
    close();
    return true;
  };
  function show(state: string) {
    if (!signal.aborted) root.render(<Handoff state={state} path={path} close={close} copy={copy} />);
  }
  show("saving");
  void decideConnection(ix, allow, action, signal).then((result) => {
    if (signal.aborted) return;
    if (typeof result === "string") return show(result);
    secret = result.token;
    show("handoff");
  }, (e) => show(e instanceof ApiError && (e.status === 403 || e.status === 410) ? "refused" : "unknown"));
}

function Handoff({ state, path, close, copy }: { state: string; path: string; close: () => void; copy: () => Promise<boolean> }) {
  const route = useRoute();
  const copying = useRef(false);
  const [failed, setFailed] = useState(false);
  useLayoutEffect(() => {
    if (location.pathname + location.search !== path) queueMicrotask(close);
  }, [route, path, close]);
  const handoff = state === "handoff";
  async function take() {
    if (copying.current) return;
    copying.current = true;
    if (!await copy()) setFailed(true);
    copying.current = false;
  }
  return <Dialog open onClose={close} title={t(handoff ? "connections.secure" : "connections.status")} footer={<>
    <Button className="min-h-11" onClick={close}>{t(handoff ? "connections.destroy" : "connections.close")}</Button>
    {handoff && <Button testId="connection-copy" tone="primary" className="min-h-11" icon="copy" onClick={() => void take()}>{t("connections.copy")}</Button>}
  </>}>
    <div className="space-y-3 text-meta leading-relaxed text-ink" data-connection-result={state}>
      <p role="status">{t(`connections.result_${state}`)}</p>
      {handoff && <>
        <div className="rounded-control bg-inset px-3 py-3 font-mono tracking-widest text-ink" aria-hidden>•••• •••• •••• ••••</div>
        <p className="text-ink-2">{t("connections.destroy_hint")}</p>
        {failed && <p role="alert">{t("connections.copy_failed")}</p>}
      </>}
    </div>
  </Dialog>;
}
