// Add a reverse pull-lease Agent (a lazy dialog): an Agent Persona can't reach (behind a firewall, on a
// laptop) pulls its tasks from this hub instead. The owner names it and picks its trust zone (POST /a2a/peers), then
// issues it a lease token with one click: a scoped device token holding only a2a.lease:<id>, minted through the hub's
// device token route. The token is shown once, to copy or hide; it is kept nowhere and never shown again (a lost one
// is signed out in Settings › Devices and another issued). Beside it, the three routes the Agent calls and how. Opened from a pull-lease peer's card, the dialog only issues a token for it.
import { Select } from "../../ui/Select";
import { useEffect, useState, type FormEvent } from "react";
import { t } from "../../i18n";
import { mintScopedDeviceToken } from "../../lib/devices";
import { errorText } from "../../lib/api";
import { a2aErrorCode, a2aErrorText, createA2APeer, leaseEndpoints, leaseScope } from "../../lib/peer-a2a";
import type { A2APeer, A2ATrustZone } from "../../lib/types";
import { Button, copyText, cx, Dialog, IconButton, SECRET_INPUT } from "../../ui/atoms";
import { ErrorNotice } from "../../ui/ErrorNotice";
import { A2A_INPUT, A2A_TEXT_INPUT, Field } from "./A2AFormParts";

const PEER_ID = /^[a-z0-9][a-z0-9._-]{0,63}$/;
const ZONES: A2ATrustZone[] = ["paired", "external"];

export function A2AAddLeaseDialog({ open, onClose, onSaved, peer: existing }: {
  open: boolean;
  onClose: () => void;
  onSaved: () => void;
  /** a pull-lease peer already added: the dialog only issues it a token */
  peer?: A2APeer;
}) {
  const [peer, setPeer] = useState<A2APeer | null>(existing ?? null);
  const [id, setId] = useState("");
  const [name, setName] = useState("");
  const [description, setDescription] = useState("");
  const [zone, setZone] = useState<A2ATrustZone>("paired");
  const [token, setToken] = useState("");
  const [issued, setIssued] = useState(false);
  const [busy, setBusy] = useState(false);
  const [problem, setProblem] = useState<{ message: string; details?: string } | null>(null);

  // the token is never kept past the dialog being shown
  useEffect(() => {
    if (!open) setToken("");
  }, [open]);

  const idOK = PEER_ID.test(id.trim());
  const ready = idOK && name.trim() !== "";

  async function add(e?: FormEvent) {
    e?.preventDefault();
    if (!ready || busy) return;
    setBusy(true);
    setProblem(null);
    try {
      const added = await createA2APeer({
        id: id.trim(), name: name.trim(), ...(description.trim() ? { description: description.trim() } : {}), binding: "reverse-pull-lease", trust_zone: zone,
      });
      setPeer(added);
      onSaved();
    } catch (err) {
      setProblem({ message: a2aErrorText(err), ...(a2aErrorCode(err) ? { details: errorText(err) } : {}) });
    } finally {
      setBusy(false);
    }
  }

  async function issue() {
    if (!peer || busy) return;
    setBusy(true);
    setProblem(null);
    try {
      setToken(await mintScopedDeviceToken(t("outbox.a2a_lease_token_name", { name: peer.name || peer.id }), [leaseScope(peer.id)]));
      setIssued(true);
    } catch (err) {
      setProblem({ message: errorText(err) });
    } finally {
      setBusy(false);
    }
  }

  async function copy() {
    setBusy(true);
    try {
      if (await copyText(token)) setToken("");
    } finally {
      setBusy(false);
    }
  }

  const close = () => !busy && onClose();
  const held = peer ? token !== "" : Boolean(id.trim() || name.trim() || description.trim());
  const footer = !peer ? (
    <>
      <Button tone="quiet" disabled={busy} onClick={onClose}>{t("common.cancel")}</Button>
      <Button tone="primary" busy={busy} disabled={!ready} onClick={() => void add()} testId="a2a-lease-add">{t("outbox.a2a_lease_add")}</Button>
    </>
  ) : (
    <Button tone={token ? "secondary" : "primary"} disabled={busy} onClick={onClose}>{t("outbox.a2a_done")}</Button>
  );

  return (
    <Dialog open={open} onClose={close} held={held} title={t(existing ? "outbox.a2a_lease_issue_title" : "outbox.a2a_lease_title")} width={540} footer={footer}>
      <div className="flex flex-col gap-3">
        {problem && <ErrorNotice message={problem.message} details={problem.details} />}
        {!peer ? (
          <form className="flex flex-col gap-3" onSubmit={(e) => void add(e)}>
            <p className="text-meta text-ink-2">{t("outbox.a2a_lease_intro")}</p>
            <Field label={t("outbox.a2a_std_id")} hint={t("outbox.a2a_std_id_hint")}>
              <input className={cx(A2A_TEXT_INPUT, "font-mono")} autoComplete="off" spellCheck={false} required maxLength={64} value={id}
                onChange={(e) => setId(e.target.value)} aria-invalid={id !== "" && !idOK} />
            </Field>
            <Field label={t("outbox.a2a_std_name")}>
              <input className={A2A_TEXT_INPUT} required maxLength={80} value={name} onChange={(e) => setName(e.target.value)} />
            </Field>
            <Field label={t("outbox.a2a_lease_description")}>
              <input className={A2A_TEXT_INPUT} maxLength={280} value={description} onChange={(e) => setDescription(e.target.value)} />
            </Field>
            <Field label={t("outbox.a2a_zone")} hint={t("outbox.a2a_zone_hint")}>
              <Select className="w-full" value={zone} onChange={(v) => setZone(v as A2ATrustZone)}
                options={ZONES.map((z) => ({ value: z, label: t(`outbox.a2a_zone_${z}_option`) }))} />
            </Field>
            <button type="submit" hidden />
          </form>
        ) : (
          <IssueStep peer={peer} fresh={!existing} token={token} issued={issued} busy={busy}
            onIssue={() => void issue()} onCopy={() => void copy()} onHide={() => setToken("")} />
        )}
      </div>
    </Dialog>
  );
}

function IssueStep({ peer, fresh, token, issued, busy, onIssue, onCopy, onHide }: {
  peer: A2APeer; fresh: boolean; token: string; issued: boolean; busy: boolean;
  onIssue: () => void; onCopy: () => void; onHide: () => void;
}) {
  const endpoints = leaseEndpoints(peer.id);
  return (
    <div className="flex flex-col gap-3" data-a2a-lease-peer={peer.id}>
      {fresh && <p className="text-meta text-ink" role="status">{t("outbox.a2a_lease_added", { id: peer.id })}</p>}
      <p className="text-meta text-ink-2">{t("outbox.a2a_lease_scope")}</p>
      {token ? (
        <div className="flex flex-col gap-2 rounded-control bg-inset p-2.5" data-a2a-lease-token="shown">
          <p role="status" className="text-meta text-ink-2">{t("outbox.a2a_lease_once")}</p>
          <input className={cx(A2A_TEXT_INPUT, "font-mono")} type="password" readOnly value={token} autoComplete="off"
            aria-label={t("outbox.a2a_lease_token")} {...SECRET_INPUT} />
          <div className="flex flex-wrap gap-2">
            <Button tone="primary" icon="copy" busy={busy} onClick={onCopy}>{t("outbox.a2a_lease_copy")}</Button>
            <Button disabled={busy} onClick={onHide}>{t("outbox.a2a_lease_hide")}</Button>
          </div>
        </div>
      ) : (
        <div className="flex flex-col gap-1.5">
          {issued && <p className="text-meta text-ink-2" role="status" data-a2a-lease-token="gone">{t("outbox.a2a_lease_gone")}</p>}
          <Button tone={issued ? "secondary" : "primary"} icon="key" className="self-start" busy={busy} onClick={onIssue} testId="a2a-lease-issue">
            {t(issued ? "outbox.a2a_lease_issue_another" : "outbox.a2a_lease_issue")}
          </Button>
        </div>
      )}
      <section className="flex flex-col gap-1.5 border-t border-line pt-2.5" aria-label={t("outbox.a2a_lease_endpoints")}>
        <h3 className="text-meta font-semibold text-ink">{t("outbox.a2a_lease_endpoints")}</h3>
        {([["pull", endpoints.pull], ["renew", endpoints.renew], ["report", endpoints.report]] as const).map(([what, url]) => (
          <div key={what} className="flex items-center gap-1.5" data-a2a-endpoint={what}>
            <div className="min-w-0 flex-1">
              <p className="text-meta text-ink">{t(`outbox.a2a_lease_${what}`)}</p>
              <p className="break-all font-mono text-submeta text-ink-3">POST {url}</p>
            </div>
            <IconButton icon="copy" label={t("outbox.a2a_lease_copy_endpoint", { what: t(`outbox.a2a_lease_${what}`) })}
              onClick={() => void copyText(url)} />
          </div>
        ))}
      </section>
      <section className="flex flex-col gap-1 border-t border-line pt-2.5" aria-label={t("outbox.a2a_lease_howto")}>
        <h3 className="text-meta font-semibold text-ink">{t("outbox.a2a_lease_howto")}</h3>
        <ol className="list-decimal space-y-1 pl-5 text-meta text-ink-2">
          <li>{t("outbox.a2a_lease_howto_1")}</li>
          <li>{t("outbox.a2a_lease_howto_2")}</li>
          <li>{t("outbox.a2a_lease_howto_3")}</li>
        </ol>
      </section>
    </div>
  );
}
