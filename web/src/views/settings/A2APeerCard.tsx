// One external Agent in Settings: how Persona reaches it (its binding), whose it is (trust
// zone), and per binding what the owner needs to judge it. A Standard A2A peer shows its interface, skills, card
// signature, the addresses it may reach and its sign-in methods with what is stored for each (set or not, an 8-character
// fingerprint, an expiry; never a secret). A peer whose card changed in a security-critical part since the owner
// approved it is paused, and a warning card names what changed with Approve new card and Disable. A pull-lease peer shows
// its activity and can have a lease token issued; a push peer shows what it said it can do.
import { formatDate, formatList, t } from "../../i18n";
import { ago } from "../../lib/format";
import {
  a2aChangedKey, a2aSchemeKey, a2aStrongWarning, a2aWarningText, credentialFor, pendingReview, peerBinding, safeHref,
} from "../../lib/peer-a2a";
import type { A2APeer, A2ASecurityScheme } from "../../lib/types";
import { Button, cx } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { A2ABindingBadge, A2AChip } from "../../ui/A2ABadges";

export function A2APeerCard({ peer: p, focused, busy, onApprove, onDisable, onIssueLease }: {
  peer: A2APeer;
  focused: boolean;
  /** "<action>:<peer id>" of the request under way, "" for none */
  busy: string;
  onApprove: (peer: A2APeer) => void;
  onDisable: (peer: A2APeer) => void;
  onIssueLease: (peer: A2APeer) => void;
}) {
  const binding = peerBinding(p);
  const review = pendingReview(p);
  return (
    <li className={cx("flex flex-col gap-2 rounded-card border bg-surface p-4 [overflow-wrap:anywhere]", focused ? "border-accent" : "border-line")} data-a2a-peer={p.id}>
      <div className="flex flex-wrap items-center gap-1.5">
        <span className="break-all text-label font-medium text-ink">{p.name || p.id}</span>
        <span className="break-all font-mono text-meta text-ink-3">{p.id}</span>
        <span className={cx("inline-flex h-5 items-center rounded-full px-2 text-meta", p.enabled && review ? "bg-field text-attention" : p.enabled ? "bg-green-tint text-green" : "bg-field text-ink-3")}>
          {t(!p.enabled ? "outbox.a2a_peer_disabled" : review ? "outbox.a2a_review_needed" : "outbox.a2a_peer_enabled")}
        </span>
        <A2ABindingBadge binding={p.binding} />
        {(p.trust_zone === "paired" || p.trust_zone === "external") && (
          <A2AChip data-a2a-zone={p.trust_zone}>{t(`outbox.a2a_zone_${p.trust_zone}`)}</A2AChip>
        )}
        {p.has_auth_token && <A2AChip>{t("outbox.a2a_peer_token")}</A2AChip>}
      </div>
      {p.managed && <p className="text-meta text-ink-2">{t("connections.managed")}</p>}
      {p.description && <p className="text-meta text-ink-2">{p.description}</p>}
      {review && <ReviewWarning peer={p} busy={busy} onApprove={onApprove} onDisable={onDisable} />}
      {binding === "standard-a2a-v1" && <StandardDetails peer={p} />}
      {binding === "reverse-pull-lease" && (
        <div className="flex flex-wrap items-center gap-x-2 gap-y-1 text-meta text-ink-2" data-a2a-lease={p.id}>
          <span>{t("outbox.a2a_lease_active", { count: p.lease?.active_leases ?? 0 })}</span>
          <span className="text-ink-3">
            {p.lease?.last_pull_at ? t("outbox.a2a_lease_last_pull", { time: ago(p.lease.last_pull_at) }) : t("outbox.a2a_lease_never_pulled")}
          </span>
          {!p.managed && <Button size="sm" tone="quiet" icon="key" className="ml-auto" onClick={() => onIssueLease(p)}>{t("outbox.a2a_lease_issue")}</Button>}
        </div>
      )}
      {p.card_error && <p className="text-meta text-red">{t("outbox.a2a_card_error", { error: p.card_error })}</p>}
    </li>
  );
}

function ReviewWarning({ peer: p, busy, onApprove, onDisable }: {
  peer: A2APeer; busy: string; onApprove: (peer: A2APeer) => void; onDisable: (peer: A2APeer) => void;
}) {
  const changed = (p.review?.changed ?? []).map((part) => {
    const key = a2aChangedKey(part);
    return key ? t(`outbox.a2a_changed_${key}`) : part;
  });
  const cardHref = safeHref(p.card_url);
  return (
    <section className="flex flex-col gap-2 rounded-card border border-attention bg-surface p-3 shadow-2xs" data-a2a-review="pending_review"
      aria-label={t("outbox.a2a_review_title")}>
      <div className="flex items-start gap-2">
        <Icon name="shield" size={16} className="mt-0.5 shrink-0 text-attention" />
        <div className="flex min-w-0 flex-col gap-1">
          <p className="text-label font-semibold text-ink">{t("outbox.a2a_review_title")}</p>
          <p className="text-meta text-ink-2">{t("outbox.a2a_review_body")}</p>
          {changed.length > 0 && (
            <p className="text-meta text-ink" data-a2a-changed={(p.review?.changed ?? []).join(",")}>
              {t("outbox.a2a_review_changed", { parts: formatList(changed) })}
            </p>
          )}
          <p className="flex flex-wrap gap-x-2 text-submeta text-ink-3">
            {p.review?.detected_at && <span>{t("outbox.a2a_review_detected", { time: ago(p.review.detected_at) })}</span>}
            {p.card_sha256 && <span className="font-mono">{t("outbox.a2a_review_card_hash", { hash: p.card_sha256.slice(0, 12) })}</span>}
            {cardHref && (
              <a href={cardHref} target="_blank" rel="noopener noreferrer" className="text-accent-ink underline underline-offset-2">{t("outbox.a2a_review_open_card")}</a>
            )}
          </p>
        </div>
      </div>
      {!p.managed && <div className="flex flex-wrap justify-end gap-2">
        {p.enabled && (
          <Button busy={busy === `disable:${p.id}`} disabled={busy !== ""} onClick={() => onDisable(p)}>{t("outbox.a2a_review_disable")}</Button>
        )}
        <Button tone="primary" busy={busy === `approve:${p.id}`} disabled={busy !== "" || !p.card_sha256} onClick={() => onApprove(p)}>
          {t("outbox.a2a_review_approve")}
        </Button>
      </div>}
    </section>
  );
}

const JWS_TONE: Record<string, "ok" | "bad" | "plain"> = { verified: "ok", failed: "bad", unsigned: "plain", off: "plain" };

function StandardDetails({ peer: p }: { peer: A2APeer }) {
  const egress = p.egress_policy && ["public_only", "allow_private", "allow_loopback"].includes(p.egress_policy) ? t(`outbox.a2a_egress_${p.egress_policy}`) : undefined;
  return (
    <div className="flex flex-col gap-1.5">
      {p.interface_url && (
        <p className="flex min-w-0 flex-wrap items-center gap-x-1.5 text-meta text-ink-2">
          <span className="min-w-0 break-all font-mono text-ink-3">{p.interface_url}</span>
        </p>
      )}
      <div className="flex flex-wrap items-center gap-1.5">
        {p.jws && (
          <A2AChip tone={JWS_TONE[p.jws.status] ?? "plain"} data-a2a-jws={p.jws.status} title={p.jws.thumbprint}>
            {p.jws.status in JWS_TONE ? t(`outbox.a2a_jws_${p.jws.status}`) : t("outbox.a2a_unknown")}
            {p.jws.kid ? ` · ${p.jws.kid}` : ""}
          </A2AChip>
        )}
        {egress && <A2AChip data-a2a-egress={p.egress_policy}>{t("outbox.a2a_egress_chip", { policy: egress })}</A2AChip>}
      </div>
      {(p.skills?.length ?? 0) > 0 && (
        <div className="flex flex-wrap gap-1" aria-label={t("outbox.a2a_skills")}>
          {p.skills!.map((s) => (
            <span key={s.id} title={s.description} className="rounded-chip bg-inset px-1.5 py-0.5 text-submeta text-ink-2" data-a2a-skill={s.id}>{s.name || s.id}</span>
          ))}
        </div>
      )}
      {(p.security_schemes?.length ?? 0) > 0 && (
        <ul className="flex flex-col gap-1" aria-label={t("outbox.a2a_schemes")}>
          {p.security_schemes!.map((s) => <SchemeRow key={s.id} peer={p} scheme={s} />)}
        </ul>
      )}
    </div>
  );
}

function SchemeRow({ peer, scheme: s }: { peer: A2APeer; scheme: A2ASecurityScheme }) {
  const kind = a2aSchemeKey(s.kind);
  const cred = credentialFor(peer, s.id);
  return (
    <li className="flex flex-col gap-0.5 rounded-control bg-inset px-2.5 py-1.5 text-meta" data-a2a-scheme={s.id}>
      <div className="flex flex-wrap items-center gap-x-1.5 gap-y-1">
        <span className="font-medium text-ink">{kind ? t(`outbox.a2a_scheme_${kind}`) : t("outbox.a2a_unknown")}</span>
        {s.detail && <span className="min-w-0 break-all font-mono text-submeta text-ink-3">{s.detail}</span>}
        {!s.supported && <A2AChip>{t("outbox.a2a_scheme_unsupported")}</A2AChip>}
        {s.supported && (
          cred?.has_credential ? (
            <A2AChip tone="ok" data-a2a-credential="set">
              {cred.fingerprint ? t("outbox.a2a_credential_set_fp", { fp: cred.fingerprint.slice(0, 8) }) : t("outbox.a2a_credential_set")}
            </A2AChip>
          ) : (
            <A2AChip tone="attention" data-a2a-credential="missing">{t("outbox.a2a_credential_missing")}</A2AChip>
          )
        )}
      </div>
      {cred?.has_credential && (cred.expires_at || cred.interface_origin) && (
        <span className="text-submeta text-ink-3">
          {[
            cred.interface_origin && t("outbox.a2a_credential_origin", { origin: cred.interface_origin }),
            cred.expires_at && t("outbox.a2a_credential_expires", { date: formatDate(cred.expires_at, { dateStyle: "medium", timeStyle: "short" }) }),
          ].filter(Boolean).join(" · ")}
        </span>
      )}
      {s.warning && (
        <span className={cx("text-submeta", a2aStrongWarning(s.warning) ? "font-medium text-attention" : "text-ink-3")} data-a2a-warning={s.warning}>
          {a2aWarningText(s.warning)}
        </span>
      )}
    </li>
  );
}
