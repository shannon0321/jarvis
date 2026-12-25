// Settings › External assistants: the Agents that already hold the lease credential the owner issued and ask to be
// added (a pairing request). Each waits here, able to do nothing, until the owner approves it with one click (it is
// added as a paired Agent that pulls its own tasks, under the name it asked with) or rejects it. Renders nothing
// while no request waits.
import { useState } from "react";
import { formatDate, t } from "../../i18n";
import { approvePairingRequest, notifyPairingChanged, rejectPairingRequest, usePairingRequests } from "../../lib/a2a-pairing";
import { errorText } from "../../lib/api";
import type { A2APairingRequest } from "../../lib/types";
import { Button, toast } from "../../ui/atoms";

const asked = (r: A2APairingRequest) => `${r.peer_id}\n${r.requested_at}`;

const WHEN: Intl.DateTimeFormatOptions = { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" };

export function A2APairingRequests({ onAdded }: { onAdded: () => void }) {
  const waiting = usePairingRequests();
  const [busy, setBusy] = useState("");
  // Decided here: out of the list at once, before the hub says so. The same peer asking again is another request.
  const [decided, setDecided] = useState<ReadonlySet<string>>(new Set());
  const requests = waiting.filter((r) => !decided.has(asked(r)));

  const decide = async (r: A2APairingRequest, action: "approve" | "reject") => {
    setBusy(`${action}:${r.peer_id}`);
    try {
      if (action === "approve") {
        const peer = await approvePairingRequest(r.peer_id);
        toast(t("outbox.a2a_pairing_approved", { name: peer.name || peer.id }), "ok");
        onAdded();
      } else {
        await rejectPairingRequest(r.peer_id);
        toast(t("outbox.a2a_pairing_rejected"), "ok");
      }
      setDecided((was) => new Set(was).add(asked(r)));
    } catch (e) {
      toast(errorText(e), "error");
      notifyPairingChanged();
    } finally {
      setBusy("");
    }
  };

  if (requests.length === 0) return null;
  return (
    <section className="flex flex-col gap-3 rounded-card border border-line bg-surface p-4" data-a2a-pairing-requests="" aria-labelledby="a2a-pairing-title">
      <div className="flex flex-col gap-1">
        <h3 id="a2a-pairing-title" className="text-label font-semibold text-ink">{t("outbox.a2a_pairing_title", { count: requests.length })}</h3>
        <p className="text-label text-ink-2">{t("outbox.a2a_pairing_hint")}</p>
      </div>
      <ul className="flex flex-col divide-y divide-line">
        {requests.map((r) => (
          <li key={r.peer_id} data-a2a-pairing={r.peer_id} className="flex flex-wrap items-center justify-between gap-3 py-3 first:pt-0 last:pb-0">
            <div className="flex min-w-0 flex-col gap-0.5">
              <span className="truncate text-label font-medium text-ink">{r.name || r.peer_id}</span>
              <span className="text-meta text-ink-3 tabular-nums">
                {t(r.credential_hint ? "outbox.a2a_pairing_meta" : "outbox.a2a_pairing_meta_bare", { id: r.peer_id, hint: r.credential_hint ?? "", time: formatDate(r.requested_at, WHEN) })}
              </span>
              {r.description && <span className="text-meta text-ink-2">{r.description}</span>}
            </div>
            <div className="flex shrink-0 gap-2">
              <Button tone="primary" testId={`a2a-pairing-approve-${r.peer_id}`} busy={busy === `approve:${r.peer_id}`} disabled={!!busy} onClick={() => void decide(r, "approve")}>
                {t("outbox.a2a_pairing_approve")}
              </Button>
              <Button tone="secondary" testId={`a2a-pairing-reject-${r.peer_id}`} busy={busy === `reject:${r.peer_id}`} disabled={!!busy} onClick={() => void decide(r, "reject")}>
                {t("outbox.a2a_pairing_reject")}
              </Button>
            </div>
          </li>
        ))}
      </ul>
    </section>
  );
}
