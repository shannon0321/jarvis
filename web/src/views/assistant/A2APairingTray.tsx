// Pending A2A pairing requests rendered inside the assistant "Needs you" tray using unified CardFrame + StreamSettledBar.
// Loaded lazily only when at least one pairing request is waiting, keeping outbox strings off the first screen.
import { useState } from "react";
import { formatDate, t } from "../../i18n";
import { errorText } from "../../lib/api";
import { approvePairingRequest, notifyPairingChanged, rejectPairingRequest } from "../../lib/a2a-pairing";
import { BASE } from "../../lib/base";
import { itemHeaders } from "../../lib/manager-choice";
import { navigate } from "../../lib/router";
import type { A2APairingRequest } from "../../lib/types";
import { Button, toast } from "../../ui/atoms";
import { StatusMark } from "../../ui/StatusMark";
import { CardFrame, StreamSettledBar } from "../../ui/CardFrame";
import { settingsHref } from "../../lib/settings-href";

const WHEN: Intl.DateTimeFormatOptions = { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" };

interface SettledPairing {
  peerId: string;
  name: string;
  choice: string;
  at: number;
}

export function A2APairingTray({ items, manager }: { items: A2APairingRequest[]; manager?: string }) {
  const [busy, setBusy] = useState("");
  const [settled, setSettled] = useState<SettledPairing[]>([]);
  const managePath = settingsHref("connections", null, false, itemHeaders(manager) ? manager : null);

  const decide = async (r: A2APairingRequest, action: "approve" | "reject") => {
    setBusy(`${action}:${r.peer_id}`);
    try {
      if (action === "approve") {
        const peer = await approvePairingRequest(r.peer_id, manager);
        toast(t("outbox.a2a_pairing_approved", { name: peer.name || peer.id }), "ok");
        setSettled((prev) => [...prev.filter((s) => s.peerId !== r.peer_id), { peerId: r.peer_id, name: peer.name || r.name || r.peer_id, choice: t("outbox.a2a_pairing_approve"), at: Date.now() }]);
      } else {
        await rejectPairingRequest(r.peer_id, manager);
        toast(t("outbox.a2a_pairing_rejected"), "ok");
        setSettled((prev) => [...prev.filter((s) => s.peerId !== r.peer_id), { peerId: r.peer_id, name: r.name || r.peer_id, choice: t("outbox.a2a_pairing_reject"), at: Date.now() }]);
      }
    } catch (e) {
      toast(errorText(e), "error");
    } finally {
      setBusy("");
      notifyPairingChanged();
    }
  };

  const settledIds = new Set(settled.map((s) => s.peerId));
  return (
    <div data-a2a-pairing-tray className="flex min-w-0 flex-col gap-2">
      {items.filter((r) => !settledIds.has(r.peer_id)).map((r) => (
        <CardFrame
          key={r.peer_id}
          kind="ask"
          as="article"
          data={{ "data-a2a-pairing-card": r.peer_id }}
          identity={
            <div className="mb-1 flex min-w-0 flex-wrap items-center gap-1.5">
              <StatusMark state="needs_you" size="sm" label={false} />
              <span className="inline-flex h-5 items-center rounded-chip bg-inset px-1.5 text-label font-medium text-attention">{t("outbox.a2a_pairing_badge")}</span>
              <a
                href={BASE + managePath}
                onClick={(e) => {
                  if (e.metaKey || e.ctrlKey || e.shiftKey || e.button !== 0) return;
                  e.preventDefault();
                  navigate(managePath);
                }}
                className="inline-flex h-5 items-center rounded-chip bg-field px-1.5 text-label text-ink-2 hover:text-ink"
              >
                {t("outbox.a2a_manage")}
              </a>
            </div>
          }
          title={t("cockpit.need_pairing", { name: r.name || r.peer_id })}
          reason={r.description}
          actions={
            <>
              <Button
                size="sm"
                tone="quiet"
                testId={`needs-a2a-pairing-reject-${r.peer_id}`}
                busy={busy === `reject:${r.peer_id}`}
                disabled={!!busy}
                onClick={() => void decide(r, "reject")}
              >
                {t("outbox.a2a_pairing_reject")}
              </Button>
              <Button
                size="sm"
                tone="primary"
                testId={`needs-a2a-pairing-approve-${r.peer_id}`}
                busy={busy === `approve:${r.peer_id}`}
                disabled={!!busy}
                onClick={() => void decide(r, "approve")}
              >
                {t("outbox.a2a_pairing_approve")}
              </Button>
            </>
          }
        >
          <p className="mt-1 break-words text-label text-ink-3 tabular-nums [overflow-wrap:anywhere]">
            {t(r.credential_hint ? "outbox.a2a_pairing_meta" : "outbox.a2a_pairing_meta_bare", {
              id: r.peer_id,
              hint: r.credential_hint ?? "",
              time: formatDate(r.requested_at, WHEN),
            })}
          </p>
        </CardFrame>
      ))}
      {settled.map((s) => (
        <StreamSettledBar
          key={s.peerId}
          data={{ "data-a2a-pairing-settled": s.peerId }}
          label={t("outbox.a2a_pairing_settled", { choice: s.choice })}
          summary={s.name}
          time={s.at}
        />
      ))}
    </div>
  );
}
