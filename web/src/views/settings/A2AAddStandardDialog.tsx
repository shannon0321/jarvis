// Add a Standard A2A v1.0 Agent (a lazy dialog). 1. The owner gives its address, the network range it may
// reach and how the card's signature is checked; the manager reads the card with no credential (POST /a2a/discover).
// 2. The owner reviews who it says it is, its interfaces, skills, signature and sign-in methods, with every warning
// (a key in the URL query is a strong one). 3. The owner picks its id and trust zone and gives a credential for each
// supported sign-in method; Save adds the peer pinned to the card hash just reviewed (a card that changed since is
// refused with a2a_card_changed, and the card is read again for another review), then stores each credential
// write-only. A token URL on another site needs the owner's explicit yes. Then the connection can be tested.
// Secrets live only in this dialog's state until stored; they are dropped on every new read of the card and on close.
import { useEffect, useState, type FormEvent, type ReactNode } from "react";
import { t } from "../../i18n";
import {
  a2aErrorCode, a2aErrorText, a2aSchemeKey, a2aStrongWarning, a2aTokenHost, a2aWarningText, createA2APeer, credentialInput,
  credentialKindFor, discoverA2A, draftState, putA2ACredential, testA2APeer, type A2ACredentialDraft,
} from "../../lib/peer-a2a";
import { errorText } from "../../lib/api";
import type {
  A2ACredentialKind, A2ACredentialSummary, A2ADiscovery, A2AEgressPolicy, A2AJWSMode, A2APeer, A2APeerTestResult,
  A2ASecurityScheme, A2ATrustZone,
} from "../../lib/types";
import { Button, cx, Dialog, SECRET_INPUT } from "../../ui/atoms";
import { ErrorNotice, Notice, type NoticeProps } from "../../ui/ErrorNotice";
import { Icon } from "../../ui/icons";
import { A2AChip } from "../../ui/A2ABadges";
import { A2A_INPUT, Field } from "./A2AFormParts";

const PEER_ID = /^[a-z0-9][a-z0-9._-]{0,63}$/;
const EGRESS: A2AEgressPolicy[] = ["public_only", "allow_private", "allow_loopback"];
const JWS_MODES: A2AJWSMode[] = ["verify_if_present", "required", "off"];
const ZONES: A2ATrustZone[] = ["external", "paired"];
const STEPS = ["url", "review", "setup"] as const;
type Step = (typeof STEPS)[number] | "done";

type Failure = { message: string; details?: string; code: string };

function failure(e: unknown): Failure {
  const code = a2aErrorCode(e);
  return { message: a2aErrorText(e), ...(code ? { details: errorText(e) } : {}), code };
}

export function A2AAddStandardDialog({ open, onClose, onSaved }: { open: boolean; onClose: () => void; onSaved: () => void }) {
  const [step, setStep] = useState<Step>("url");
  const [url, setUrl] = useState("");
  const [egress, setEgress] = useState<A2AEgressPolicy>("public_only");
  const [jwsMode, setJwsMode] = useState<A2AJWSMode>("verify_if_present");
  const [pin, setPin] = useState("");
  const [discovery, setDiscovery] = useState<A2ADiscovery | null>(null);
  const [reread, setReread] = useState(false);
  const [id, setId] = useState("");
  const [name, setName] = useState("");
  const [zone, setZone] = useState<A2ATrustZone>("external");
  const [drafts, setDrafts] = useState<Record<string, A2ACredentialDraft>>({});
  const [confirmHost, setConfirmHost] = useState<Record<string, string>>({});
  const [confirmed, setConfirmed] = useState<Record<string, boolean>>({});
  const [peer, setPeer] = useState<A2APeer | null>(null);
  const [saved, setSaved] = useState<Record<string, A2ACredentialSummary>>({});
  const [busy, setBusy] = useState(false);
  const [problem, setProblem] = useState<Failure | null>(null);
  const [test, setTest] = useState<A2APeerTestResult | null>(null);

  // no secret outlives the dialog being shown
  useEffect(() => {
    if (!open) setDrafts({});
  }, [open]);

  const schemes = (discovery?.security_schemes ?? []).map((s) => ({ scheme: s, kind: credentialKindFor(s) }));
  const usable = schemes.filter((x): x is { scheme: A2ASecurityScheme; kind: A2ACredentialKind } => x.kind !== null);
  const blockedBy = !discovery ? "" : discovery.jws?.status === "failed" ? "jws" : !discovery.interfaces.some((i) => i.supported) ? "iface" : "";
  const partial = usable.find(({ scheme, kind }) => !saved[scheme.id] && draftState(kind, drafts[scheme.id]) === "partial");
  const unconfirmed = usable.find(({ scheme }) => confirmHost[scheme.id] !== undefined && !confirmed[scheme.id] && !saved[scheme.id]);
  const idOK = PEER_ID.test(id.trim());

  async function discover(again: boolean) {
    setBusy(true);
    setProblem(null);
    try {
      const found = await discoverA2A({
        url: url.trim(), egress_policy: egress, jws_mode: jwsMode, ...(pin.trim() ? { pinned_thumbprint: pin.trim() } : {}),
      });
      setDiscovery(found);
      // a new card may send a secret elsewhere: what was typed for the old one is dropped
      setDrafts({});
      setConfirmHost({});
      setConfirmed({});
      if (!again) {
        setId(PEER_ID.test(found.suggested_id) ? found.suggested_id : "");
        setName(found.name);
      }
      setReread(again);
      setStep("review");
    } catch (e) {
      setProblem(failure(e));
    } finally {
      setBusy(false);
    }
  }

  async function save() {
    if (!discovery || busy) return;
    setBusy(true);
    setProblem(null);
    let added = peer;
    try {
      if (!added) {
        added = await createA2APeer({
          id: id.trim(), ...(name.trim() ? { name: name.trim() } : {}), binding: "standard-a2a-v1", card_url: discovery.card_url,
          trust_zone: zone, egress_policy: egress, jws_mode: jwsMode, ...(pin.trim() ? { pinned_thumbprint: pin.trim() } : {}),
          approved_sha256: discovery.card_sha256,
        });
        setPeer(added);
        onSaved();
      }
    } catch (e) {
      setProblem(failure(e));
      setBusy(false);
      return;
    }
    let left = false;
    for (const { scheme, kind } of usable) {
      if (saved[scheme.id]) continue;
      const input = credentialInput(kind, drafts[scheme.id], confirmed[scheme.id] ?? false);
      if (!input) continue;
      try {
        const summary = await putA2ACredential(added.id, scheme.id, input);
        setSaved((s) => ({ ...s, [scheme.id]: summary }));
        setDrafts((d) => {
          const rest = { ...d };
          delete rest[scheme.id];
          return rest;
        });
      } catch (e) {
        left = true;
        if (a2aErrorCode(e) === "a2a_token_url_unconfirmed") setConfirmHost((h) => ({ ...h, [scheme.id]: a2aTokenHost(e, scheme) || scheme.id }));
        else setProblem(failure(e));
      }
    }
    setBusy(false);
    if (!left) {
      onSaved();
      setStep("done");
    }
  }

  async function runTest() {
    if (!peer) return;
    setBusy(true);
    setProblem(null);
    try {
      setTest(await testA2APeer(peer.id));
    } catch (e) {
      setProblem(failure(e));
    } finally {
      setBusy(false);
    }
  }

  const close = () => !busy && onClose();
  const setDraft = (scheme: string, patch: A2ACredentialDraft) => setDrafts((d) => ({ ...d, [scheme]: { ...d[scheme], ...patch } }));

  const footer = step === "url" ? (
    <>
      <Button tone="quiet" disabled={busy} onClick={onClose}>{t("common.cancel")}</Button>
      <Button tone="primary" busy={busy} disabled={!url.trim()} testId="a2a-read-card"
        onClick={() => void discover(false)}>{t("outbox.a2a_std_read")}</Button>
    </>
  ) : step === "review" ? (
    <>
      <Button tone="quiet" disabled={busy} onClick={() => setStep("url")}>{t("outbox.a2a_std_back")}</Button>
      <Button tone="primary" disabled={busy || blockedBy !== ""} onClick={() => setStep("setup")} testId="a2a-continue">{t("outbox.a2a_std_continue")}</Button>
    </>
  ) : step === "setup" ? (
    <>
      <Button tone="quiet" disabled={busy || peer !== null} onClick={() => setStep("review")}>{t("outbox.a2a_std_back")}</Button>
      <Button tone="primary" busy={busy} disabled={!idOK || !!partial || !!unconfirmed} onClick={() => void save()} testId="a2a-save">
        {t("outbox.a2a_std_save")}
      </Button>
    </>
  ) : (
    <>
      <Button busy={busy} icon="activity" onClick={() => void runTest()} testId="a2a-test">{t("outbox.a2a_test")}</Button>
      <Button tone="primary" disabled={busy} onClick={onClose}>{t("outbox.a2a_done")}</Button>
    </>
  );

  return (
    <Dialog open={open} onClose={close} held={step !== "done" && Boolean(url.trim() || pin.trim())} title={t("outbox.a2a_std_title")} width={560} footer={footer}>
      <div className="flex flex-col gap-3" data-a2a-step={step}>
        {step !== "done" && (
          <ol className="flex flex-wrap gap-x-3 gap-y-1 text-submeta" aria-label={t("outbox.a2a_std_steps")}>
            {STEPS.map((s, i) => (
              <li key={s} aria-current={s === step ? "step" : undefined} className={cx("flex items-center gap-1", s === step ? "font-semibold text-ink" : "text-ink-3")}>
                <span className="tabular-nums">{i + 1}</span>
                {t(`outbox.a2a_std_step_${s}`)}
              </li>
            ))}
          </ol>
        )}
        {problem && (
          <ErrorNotice message={problem.message} details={problem.details}
            actions={problem.code === "a2a_card_changed" ? (
              <Button tone="secondary" busy={busy} onClick={() => void discover(true)} testId="a2a-read-again">{t("outbox.a2a_std_read_again")}</Button>
            ) : undefined} />
        )}
        {step === "url" && (
          <form className="flex flex-col gap-3" onSubmit={(e: FormEvent) => { e.preventDefault(); if (url.trim() && !busy) void discover(false); }}>
            <Field label={t("outbox.a2a_std_url")} hint={t("outbox.a2a_std_url_hint")}>
              <input className={A2A_INPUT} type="url" inputMode="url" autoComplete="off" spellCheck={false} required value={url}
                placeholder="https://agent.example.com" onChange={(e) => setUrl(e.target.value)} />
            </Field>
            <Field label={t("outbox.a2a_std_egress")}>
              <select className={A2A_INPUT} value={egress} onChange={(e) => setEgress(e.target.value as A2AEgressPolicy)}>
                {EGRESS.map((p) => <option key={p} value={p}>{t(`outbox.a2a_egress_${p}`)}</option>)}
              </select>
            </Field>
            <Field label={t("outbox.a2a_std_jws")}>
              <select className={A2A_INPUT} value={jwsMode} onChange={(e) => setJwsMode(e.target.value as A2AJWSMode)}>
                {JWS_MODES.map((m) => <option key={m} value={m}>{t(`outbox.a2a_jws_mode_${m}`)}</option>)}
              </select>
            </Field>
            <Field label={t("outbox.a2a_std_pin")} hint={t("outbox.a2a_std_pin_hint")}>
              <input className={cx(A2A_INPUT, "font-mono")} autoComplete="off" spellCheck={false} value={pin} maxLength={128} onChange={(e) => setPin(e.target.value)} />
            </Field>
          </form>
        )}
        {step === "review" && discovery && <Review discovery={discovery} reread={reread} blockedBy={blockedBy} />}
        {step === "setup" && discovery && (
          <div className="flex flex-col gap-3">
            <Field label={t("outbox.a2a_std_id")} hint={t("outbox.a2a_std_id_hint")}>
              <input className={cx(A2A_INPUT, "font-mono")} autoComplete="off" spellCheck={false} required maxLength={64} value={id}
                disabled={peer !== null} onChange={(e) => setId(e.target.value)} aria-invalid={id !== "" && !idOK} />
            </Field>
            <Field label={t("outbox.a2a_std_name")}>
              <input className={A2A_INPUT} maxLength={80} value={name} disabled={peer !== null} onChange={(e) => setName(e.target.value)} />
            </Field>
            <Field label={t("outbox.a2a_zone")} hint={t("outbox.a2a_zone_hint")}>
              <select className={A2A_INPUT} value={zone} disabled={peer !== null} onChange={(e) => setZone(e.target.value as A2ATrustZone)}>
                {ZONES.map((z) => <option key={z} value={z}>{t(`outbox.a2a_zone_${z}_option`)}</option>)}
              </select>
            </Field>
            <section className="flex flex-col gap-2" aria-label={t("outbox.a2a_std_credentials")}>
              <div>
                <p className="text-meta font-semibold text-ink">{t("outbox.a2a_std_credentials")}</p>
                <p className="text-submeta text-ink-3">{usable.length ? t("outbox.a2a_std_credentials_hint") : t("outbox.a2a_std_no_credentials")}</p>
              </div>
              {usable.map(({ scheme, kind }) => (
                <CredentialFields key={scheme.id} scheme={scheme} kind={kind} draft={drafts[scheme.id]} saved={saved[scheme.id]}
                  host={confirmHost[scheme.id]} confirmed={confirmed[scheme.id] ?? false} disabled={busy}
                  onDraft={(patch) => setDraft(scheme.id, patch)} onConfirm={(on) => setConfirmed((c) => ({ ...c, [scheme.id]: on }))} />
              ))}
              {schemes.filter((x) => x.kind === null).map(({ scheme }) => (
                <p key={scheme.id} className="text-submeta text-ink-3" data-a2a-skipped={scheme.id}>
                  {t("outbox.a2a_std_scheme_skipped", { scheme: schemeName(scheme) })}
                </p>
              ))}
              {partial && <p className="text-meta text-attention" role="status">{t("outbox.a2a_cred_partial", { scheme: schemeName(partial.scheme) })}</p>}
            </section>
          </div>
        )}
        {step === "done" && peer && (
          <div className="flex flex-col gap-2" role="status">
            <p className="flex items-center gap-1.5 text-label text-ink">
              <Icon name="check" size={14} className="text-green" />
              {t("outbox.a2a_std_added", { name: peer.name || peer.id, id: peer.id })}
            </p>
            {Object.entries(saved).map(([scheme, summary]) => (
              <p key={scheme} className="text-meta text-ink-2" data-a2a-saved={scheme}>
                {scheme} · {summary.fingerprint ? t("outbox.a2a_credential_set_fp", { fp: summary.fingerprint.slice(0, 8) }) : t("outbox.a2a_credential_set")}
              </p>
            ))}
            {test && <TestResult result={test} />}
          </div>
        )}
      </div>
    </Dialog>
  );
}

function schemeName(s: A2ASecurityScheme): string {
  const key = a2aSchemeKey(s.kind);
  return `${key ? t(`outbox.a2a_scheme_${key}`) : s.kind} (${s.id})`;
}

/** What needs a second look: a neutral card with the amber mark beside its first line (DESIGN_SYSTEM.md 3.2). The
 *  words stay at the dialog's own size, so that a warning is never smaller than the plain ones around it. */
function Caution({ message, ...props }: Omit<NoticeProps, "tone" | "compact" | "icon" | "className">) {
  return <Notice tone="attention" compact className="items-start" icon={<Icon name="warning" size={14} className="mt-px" />}
    message={<span className="text-meta font-medium">{message}</span>} {...props} />;
}

function Warning({ code }: { code: string }) {
  if (a2aStrongWarning(code)) return <Caution data-a2a-warning={code} message={a2aWarningText(code)} />;
  return (
    <p data-a2a-warning={code} className="flex items-start gap-1.5 text-meta text-ink-2">
      <Icon name="warning" size={14} className="mt-0.5 shrink-0 text-ink-3" />
      <span className="min-w-0 break-words">{a2aWarningText(code)}</span>
    </p>
  );
}

const JWS_TONE: Record<string, "ok" | "bad" | "plain"> = { verified: "ok", failed: "bad", unsigned: "plain", off: "plain" };

function Review({ discovery: d, reread, blockedBy }: { discovery: A2ADiscovery; reread: boolean; blockedBy: string }) {
  const strong = d.warnings.filter((w) => a2aStrongWarning(w));
  const rest = d.warnings.filter((w) => !a2aStrongWarning(w));
  return (
    <div className="flex flex-col gap-3" data-a2a-discovery={d.card_sha256}>
      {reread && <Caution role="status" message={t("outbox.a2a_std_changed_notice")} />}
      {strong.map((w) => <Warning key={w} code={w} />)}
      <div className="flex flex-col gap-1">
        <div className="flex flex-wrap items-center gap-1.5">
          <span className="text-card-title font-semibold leading-5 text-ink">{d.name}</span>
          {d.version && <A2AChip mono>{t("outbox.a2a_std_version", { version: d.version })}</A2AChip>}
        </div>
        {d.provider && <p className="text-meta text-ink-2">{t("outbox.a2a_std_provider", { provider: d.provider })}</p>}
        {d.description && <p className="whitespace-pre-wrap break-words text-meta text-ink-2 line-clamp-6">{d.description}</p>}
        <p className="break-all font-mono text-submeta text-ink-3">{d.card_url}</p>
      </div>
      <ReviewBlock title={t("outbox.a2a_std_interfaces")}>
        <ul className="flex flex-col gap-1">
          {d.interfaces.map((i) => (
            <li key={`${i.protocol_binding} ${i.url}`} className="flex min-w-0 flex-wrap items-center gap-1.5 text-meta" data-a2a-interface={i.supported ? "supported" : "unsupported"}>
              <span className="min-w-0 break-all font-mono text-ink-2">{i.url}</span>
              <A2AChip tone={i.supported ? "ok" : "plain"}>{t(i.supported ? "outbox.a2a_std_iface_supported" : "outbox.a2a_std_iface_unsupported")}</A2AChip>
            </li>
          ))}
        </ul>
        <div className="flex flex-wrap gap-1.5">
          <A2AChip>{t(d.streaming ? "outbox.a2a_std_streaming_yes" : "outbox.a2a_std_streaming_no")}</A2AChip>
          <A2AChip tone={JWS_TONE[d.jws?.status] ?? "plain"} data-a2a-jws={d.jws?.status}>
            {d.jws?.status in JWS_TONE ? t(`outbox.a2a_jws_${d.jws.status}`) : d.jws?.status}{d.jws?.kid ? ` · ${d.jws.kid}` : ""}
          </A2AChip>
        </div>
        {d.jws?.thumbprint && <p className="break-all font-mono text-submeta text-ink-3">{t("outbox.a2a_jws_thumbprint", { thumbprint: d.jws.thumbprint })}</p>}
        {d.jws?.error && <p className="break-words text-meta text-red">{t("outbox.a2a_jws_error", { error: d.jws.error })}</p>}
      </ReviewBlock>
      <ReviewBlock title={t("outbox.a2a_skills")}>
        {d.skills.length === 0 ? <p className="text-meta text-ink-3">{t("outbox.a2a_std_no_skills")}</p> : (
          <ul className="flex flex-col gap-1">
            {d.skills.map((s) => (
              <li key={s.id} className="text-meta" data-a2a-skill={s.id}>
                <span className="font-medium text-ink">{s.name || s.id}</span>
                {s.description && <span className="text-ink-2"> · {s.description}</span>}
                {(s.tags?.length ?? 0) > 0 && <span className="ml-1 text-submeta text-ink-3">{s.tags!.join(" · ")}</span>}
              </li>
            ))}
          </ul>
        )}
      </ReviewBlock>
      <ReviewBlock title={t("outbox.a2a_schemes")}>
        {d.security_schemes.length === 0 ? <p className="text-meta text-ink-3">{t("outbox.a2a_std_no_schemes")}</p> : (
          <ul className="flex flex-col gap-1.5">
            {d.security_schemes.map((s) => (
              <li key={s.id} className="flex flex-col gap-1 text-meta" data-a2a-scheme={s.id}>
                <span className="flex flex-wrap items-center gap-1.5">
                  <span className="font-medium text-ink">{schemeName(s)}</span>
                  {s.detail && <span className="break-all font-mono text-submeta text-ink-3">{s.detail}</span>}
                  <A2AChip tone={s.supported ? "ok" : "plain"}>{t(s.supported ? "outbox.a2a_std_iface_supported" : "outbox.a2a_scheme_unsupported")}</A2AChip>
                </span>
                {s.warning && <Warning code={s.warning} />}
              </li>
            ))}
          </ul>
        )}
      </ReviewBlock>
      {rest.length > 0 && (
        <ReviewBlock title={t("outbox.a2a_std_warnings")}>
          {rest.map((w) => <Warning key={w} code={w} />)}
        </ReviewBlock>
      )}
      {blockedBy && <p className="text-meta text-red" role="alert">{t(blockedBy === "jws" ? "outbox.a2a_std_blocked_jws" : "outbox.a2a_std_blocked_iface")}</p>}
    </div>
  );
}

function ReviewBlock({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section className="flex flex-col gap-1.5 border-t border-line pt-2.5" aria-label={title}>
      <h3 className="text-meta font-semibold text-ink">{title}</h3>
      {children}
    </section>
  );
}

function CredentialFields({ scheme, kind, draft, saved, host, confirmed, disabled, onDraft, onConfirm }: {
  scheme: A2ASecurityScheme;
  kind: A2ACredentialKind;
  draft: A2ACredentialDraft | undefined;
  saved: A2ACredentialSummary | undefined;
  /** the token URL's host when the manager asked for the owner's yes to it */
  host: string | undefined;
  confirmed: boolean;
  disabled: boolean;
  onDraft: (patch: A2ACredentialDraft) => void;
  onConfirm: (on: boolean) => void;
}) {
  const title = schemeName(scheme);
  const secret = (field: keyof A2ACredentialDraft, label: string) => (
    <Field label={label}>
      <input className={cx(A2A_INPUT, "font-mono")} type="password" autoComplete="new-password" value={draft?.[field] ?? ""} disabled={disabled}
        data-a2a-secret={field} onChange={(e) => onDraft({ [field]: e.target.value })} {...SECRET_INPUT} />
    </Field>
  );
  const plain = (field: keyof A2ACredentialDraft, label: string, hint?: string) => (
    <Field label={label} hint={hint}>
      <input className={A2A_INPUT} autoComplete="off" spellCheck={false} value={draft?.[field] ?? ""} disabled={disabled}
        data-a2a-field={field} onChange={(e) => onDraft({ [field]: e.target.value })} />
    </Field>
  );
  return (
    <fieldset className="flex flex-col gap-2 rounded-control bg-inset p-2.5" data-a2a-credential-form={scheme.id}>
      <legend className="sr-only">{title}</legend>
      <div className="flex flex-wrap items-center gap-1.5 text-meta">
        <span className="font-medium text-ink" aria-hidden>{title}</span>
        <A2AChip>{t(`outbox.a2a_cred_${kind}`)}</A2AChip>
        {scheme.detail && <span className="break-all font-mono text-submeta text-ink-3">{scheme.detail}</span>}
      </div>
      {scheme.warning && <Warning code={scheme.warning} />}
      {saved ? (
        <p className="text-meta text-green" data-a2a-saved={scheme.id}>
          {saved.fingerprint ? t("outbox.a2a_credential_set_fp", { fp: saved.fingerprint.slice(0, 8) }) : t("outbox.a2a_credential_set")}
        </p>
      ) : (
        <>
          {kind === "bearer" && secret("token", t("outbox.a2a_cred_token"))}
          {kind === "basic" && <>{plain("username", t("outbox.a2a_cred_username"))}{secret("password", t("outbox.a2a_cred_password"))}</>}
          {kind === "api_key" && secret("key", t("outbox.a2a_cred_key"))}
          {kind === "oauth2_client_credentials" && (
            <>
              {plain("client_id", t("outbox.a2a_cred_client_id"))}
              {secret("client_secret", t("outbox.a2a_cred_client_secret"))}
              {plain("scopes", t("outbox.a2a_cred_scopes"), t("outbox.a2a_cred_scopes_hint"))}
            </>
          )}
          {host !== undefined && (
            <Caution data-a2a-token-url={host} message={t("outbox.a2a_cred_token_url_unconfirmed")}
              description={<label className="flex min-h-11 items-center gap-2 text-meta text-ink">
                <input type="checkbox" className="focus-ring" checked={confirmed} disabled={disabled} onChange={(e) => onConfirm(e.target.checked)} />
                {t("outbox.a2a_cred_confirm_token_url", { host })}
              </label>} />
          )}
        </>
      )}
    </fieldset>
  );
}

function TestResult({ result }: { result: A2APeerTestResult }) {
  const known = (v: string, list: string[]) => list.includes(v);
  const found = (
    <>
      <p data-a2a-test-card={result.card}>{known(result.card, ["ok", "changed", "error"]) ? t(`outbox.a2a_test_card_${result.card}`) : result.card}</p>
      <p data-a2a-test-auth={result.auth}>{known(result.auth, ["ok", "missing", "error", "none"]) ? t(`outbox.a2a_test_auth_${result.auth}`) : result.auth}</p>
      {result.detail && <p className="break-words font-mono text-submeta text-ink-2">{result.detail}</p>}
    </>
  );
  if (!result.ok) {
    return <Caution data-a2a-test="failed" message={t("outbox.a2a_test_failed")}
      description={<div className="flex flex-col gap-1">{found}</div>} />;
  }
  return (
    <div className="flex flex-col gap-1 rounded-control bg-inset px-3 py-2 text-meta text-ink shadow-hairline" data-a2a-test="ok">
      <p className="flex items-center gap-1.5 font-medium"><Icon name="check" size={13} className="shrink-0 text-green" />{t("outbox.a2a_test_ok")}</p>
      {found}
    </div>
  );
}
