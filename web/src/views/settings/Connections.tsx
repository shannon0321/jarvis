import { useCallback, useEffect, useRef, useState } from "react";
import { t } from "../../i18n";
import { errorText } from "../../lib/api";
import { prefillPersona } from "../../lib/outbox";
import { href, onLinkClick } from "../../lib/router";
import { a2aErrorText, approveA2ACard, listPeers, updateA2APeer } from "../../lib/peer-a2a";
import type { A2APeer } from "../../lib/types";
import { Button, Loading, toast } from "../../ui/atoms";
import { ErrorNotice } from "../../ui/ErrorNotice";
import { lazyDialog } from "../../ui/LazyOverlay";
import { A2APairingRequests } from "./A2APairingRequests";
import { A2APeerCard } from "./A2APeerCard";

const AddStandardAgent = lazyDialog(() => import("./A2AAddStandardDialog").then((m) => m.A2AAddStandardDialog));
const AddLeaseAgent = lazyDialog(() => import("./A2AAddLeaseDialog").then((m) => m.A2AAddLeaseDialog));

export function Connections({ focus }: { focus: string | null }) {
  const [peers, setPeers] = useState<A2APeer[] | null>(null);
  const [busy, setBusy] = useState("");
  const [error, setError] = useState("");
  const [adding, setAdding] = useState(false);
  const [dialog, setDialog] = useState<"standard" | "lease" | A2APeer | null>(null);
  const asked = useRef(0);
  const load = useCallback(async () => {
    const n = ++asked.current;
    try {
      const { peers } = await listPeers();
      if (asked.current === n) {
        setPeers(peers);
        setError("");
      }
    } catch (e) {
      if (asked.current === n) setError(errorText(e));
    }
  }, []);
  useEffect(() => {
    void load();
    return () => { asked.current++; };
  }, [load]);
  const selected = peers?.find((p) => p.id === focus);
  const list = useRef<HTMLUListElement>(null);
  useEffect(() => {
    if (selected) {
      const row = [...list.current!.children].find((el) => el.getAttribute("data-a2a-peer") === selected.id);
      row?.scrollIntoView?.({ block: "center" });
    }
  }, [selected]);

  const changePeer = async (peer: A2APeer, action: "approve" | "disable") => {
    setBusy(`${action}:${peer.id}`);
    try {
      const next = action === "approve" ? await approveA2ACard(peer.id, peer.card_sha256 ?? "") : await updateA2APeer(peer.id, { enabled: false });
      setPeers((list) => list?.map((x) => (x.id === next.id ? next : x)) ?? null);
      toast(t(action === "approve" ? "outbox.a2a_review_approved" : "outbox.a2a_peer_disabled_done"), "ok");
    } catch (e) {
      toast(a2aErrorText(e), "error");
      void load();
    } finally {
      setBusy("");
    }
  };

  const closed = () => setDialog(null);
  const tasks = { name: "todos", view: "external" } as const;
  return (
    <section className="flex flex-col gap-4" data-connections="">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h2 className="text-card-title font-semibold text-ink">{t("settings-nav.tab_connections")}</h2>
        <a className="touch-hit text-label text-accent-ink" href={href(tasks)} onClick={(e) => onLinkClick(e, tasks)}>{t("todos.delegations")}</a>
      </div>
      <div className="flex flex-col gap-3 rounded-card border border-line bg-surface p-4">
        <p className="text-label text-ink-2">{t(peers?.length === 0 ? "outbox.a2a_no_peers" : "settings-nav.hint_connections")}</p>
        <div className="flex flex-wrap gap-2">
          <Button tone="primary" onClick={() => void prefillPersona(t("settings-connections.connect_intent"))}>{t("outbox.a2a_connect_chat")}</Button>
          <Button tone="secondary" icon="plus" testId="connection-manual" expanded={adding} onClick={() => setAdding(!adding)}>{t("outbox.a2a_manual")}</Button>
          <Button tone="quiet" icon="retry" disabled={!!busy} onClick={() => void load()}>{t("outbox.refresh")}</Button>
        </div>
        {adding && (
          <div className="flex flex-wrap gap-2 border-t border-line pt-3">
            <Button testId="a2a-add-standard" onClick={() => setDialog("standard")}>{t("outbox.a2a_add_standard")}</Button>
            <Button testId="a2a-add-lease" onClick={() => setDialog("lease")}>{t("outbox.a2a_add_lease")}</Button>
          </div>
        )}
      </div>
      <A2APairingRequests onAdded={() => void load()} />
      {error && <ErrorNotice message={t("outbox.a2a_load_failed")} details={error} />}
      {!error && !peers && <Loading />}
      {focus && peers && !selected && <p role="status" className="text-label text-ink-2">{t("outbox.a2a_err_peer_unknown")}</p>}
      <ul ref={list} className="flex flex-col gap-3">
        {peers?.map((p) => <A2APeerCard key={p.id} peer={p} focused={p === selected} busy={busy}
          onApprove={(peer) => void changePeer(peer, "approve")} onDisable={(peer) => void changePeer(peer, "disable")}
          onIssueLease={setDialog} />)}
      </ul>
      {dialog === "standard" && <AddStandardAgent open onClose={closed} onSaved={load} />}
      {dialog && dialog !== "standard" && <AddLeaseAgent open peer={dialog === "lease" ? undefined : dialog} onClose={closed} onSaved={load} />}
    </section>
  );
}
