import { Select } from "../../ui/Select";
import { useEffect, useId, useRef, type Dispatch, type ReactNode, type SetStateAction } from "react";
import { launcherNameProblem, displayNameProblem } from "../../lib/launcher-presets";
import { asksAuth, authLabel, chosenAuth, fallbackTitle, headerRuntimeHint, headersProblem, referencePending, testText, type ConnectField, type ProviderForm, type ProviderView, type TestResult } from "../../lib/providers";
import type { Machine } from "../../lib/types";
import { Button, cx } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { Segmented } from "../assistant/parts";
import { BusyLine, Disclosure, FIELD, KeyField, Labelled, LineAction, SecretField, TextField } from "./ProviderFields";
import type { useProviderWizardForm } from "./use-provider-wizard-form";
import type { FoundModels, useGatewayProbes } from "./use-provider-wizard-probes";
import { t } from "../../i18n";

/** Keep the field in view while its disclosure opens. */
const REVEAL_MS = 500;
const oneLine = (s: string) => s.replace(/[\r\n]+/g, "").trim();

type ConnectProps = Pick<ReturnType<typeof useProviderWizardForm>, "f" | "setF" | "set"> & {
  old: ProviderView | null;
  kindField: ReactNode;
  addressHint: string;
  autoAuth: boolean;
  autoName: boolean;
  keyRefs: boolean;
  machines: Machine[];
  more: boolean;
  setMore: Dispatch<SetStateAction<boolean>>;
  flagged: { field: ConnectField } | null;
  shownProblem: (field: ConnectField) => string | undefined;
  hasLegacyChat: boolean;
  probes: ReturnType<typeof useGatewayProbes>;
  next: () => void;
};

export function ProviderWizardConnect({
  f, setF, set, kindField, addressHint, old, autoAuth, autoName, keyRefs, machines, more, setMore, flagged, shownProblem,
  hasLegacyChat, probes, next,
}: ConnectProps) {
  const { probeModel, setProbeModel, model, canProbe, testing, test, discovering, found, waiting, testByHand, runDiscover, setUrlTyping } = probes;
  const isNew = !old;
  const openAI = f.kind === "api" && (f.api === "responses" || f.api === "chat");
  const viaId = useId();
  const moreRef = useRef<HTMLDivElement>(null);
  const authRef = useRef<HTMLDivElement>(null);
  const revealAuth = useRef(false);
  const fieldsRef = useRef<HTMLDivElement>(null);
  const flagging = useRef(false);
  const urlPaste = useRef<string | null>(null);

  useEffect(() => {
    if (!more || !revealAuth.current) return;
    revealAuth.current = false;
    authRef.current?.querySelector<HTMLElement>('[role="radio"][aria-checked="true"]')?.focus({ preventScroll: true });
    const until = performance.now() + REVEAL_MS;
    let frame = 0;
    const follow = () => {
      moreRef.current?.scrollIntoView?.({ block: "nearest" });
      if (performance.now() < until) frame = requestAnimationFrame(follow);
    };
    follow();
    return () => cancelAnimationFrame(frame);
  }, [more]);
  // The field Next flagged takes the focus and is followed into view while a fold it is in opens, its problem with it.
  useEffect(() => {
    if (!flagged) return;
    const box = fieldsRef.current?.querySelector<HTMLElement>(`[data-provider-field="${flagged.field}"]`);
    flagging.current = true;
    box?.querySelector<HTMLElement>("input, textarea")?.focus({ preventScroll: true });
    flagging.current = false;
    const until = performance.now() + REVEAL_MS;
    let frame = 0;
    const follow = () => {
      box?.scrollIntoView?.({ block: "nearest" });
      if (performance.now() < until) frame = requestAnimationFrame(follow);
    };
    follow();
    return () => cancelAnimationFrame(frame);
  }, [flagged]);

  // A gateway's startup ID: typed for a new one (where the hub makes one up, only if wanted, under "More options"), and
  // read-only on a saved one, whose launches and settings refer to it (#5029).
  const idInMore = autoName || !isNew;
  // How the gateway is signed in to: under "More options" with Automatic where the hub finds it (#5329), except where it
  // chooses nothing (asksAuth: Responses and Chat Completions always use Bearer, Codex and Antigravity launch with their
  // own key variables); an older hub keeps its two-way choice on the step as it was.
  const authInMore = autoAuth && asksAuth(f);
  const authField = (
    <Labelled label={t("settings-providerwizard.auth")}
      hint={f.auth === "auto" ? t("settings-providerwizard.auth_auto_hint") : f.auth === "bearer" ? t("settings-providerwizard.auth_bearer_hint") : t("settings-providerwizard.auth_key_hint")}>
      <Segmented<ProviderForm["auth"]> label={t("settings-providerwizard.auth")} value={f.auth} onChange={set("auth")}
        options={[...(autoAuth ? [{ v: "auto" as const, label: t("settings-providerwizard.auth_auto") }] : []), { v: "bearer", label: authLabel("bearer") }, { v: "api_key", label: authLabel("api_key") }]} />
    </Labelled>
  );
  const idField = (
    <TextField field="name" label={t("settings-providerwizard.startup_id")} value={f.name} onChange={set("name")} disabled={!isNew} mono
      placeholder={!isNew ? undefined : autoName ? t("settings-providerwizard.startup_id_auto") : t("settings-providerwizard.name_placeholder", { example: "my_gateway" })}
      error={shownProblem("name") ?? (isNew ? launcherNameProblem(f.name) : undefined)} hint={isNew ? t("settings-providerwizard.startup_id_hint") : t("settings-providerwizard.startup_id_fixed")} />
  );

  return (
    <div ref={fieldsRef} className="flex flex-col gap-3">
      {/* left empty, the provider shows what the placeholder says (the hub names a new one after its host) */}
      <TextField field="display_name" label={t("settings-providerwizard.display_name")} value={f.display_name} onChange={set("display_name")}
        placeholder={fallbackTitle(f, autoName) || t("settings-providerwizard.display_name_placeholder")} error={displayNameProblem(f.display_name)} hint={t("settings-providerwizard.display_name_hint")} />
      {!idInMore && idField}
      {kindField}
      {isNew && f.kind === "api" && (
        <Labelled label={t("settings-providerwizard.api_protocol")}>
          <Segmented<ProviderForm["api"]> wrap label={t("settings-providerwizard.api_protocol")} value={f.api} onChange={set("api")} options={[{ v: "messages", label: "Anthropic Messages" }, { v: "responses", label: "OpenAI Responses" }, { v: "chat", label: t("settings-providerwizard.protocol_chat") }]} />
        </Labelled>
      )}
      <TextField field="base_url" label={t("settings-providerwizard.base_url")} value={f.base_url} mono inputMode="url" placeholder="https://…" error={shownProblem("base_url")}
        onChange={(v) => {
          // typed, or a paste into part of it; a paste over all of it is the address as the user has it
          setUrlTyping(urlPaste.current === null || oneLine(urlPaste.current) !== v.trim());
          urlPaste.current = null;
          set("base_url")(v);
        }}
        onPaste={(e) => {
          const el = e.currentTarget;
          const whole = el.selectionStart === 0 && el.selectionEnd === el.value.length;
          const text = e.clipboardData.getData("text/plain");
          urlPaste.current = whole ? text : null;
          // the same text again changes nothing, so no change follows: it counts here
          if (whole && oneLine(text) === el.value.trim()) setUrlTyping(false);
        }}
        // left for another field or the page; the window losing focus keeps the field focused, and the URL unfinished
        onBlur={(e) => !flagging.current && document.activeElement !== e.currentTarget && setUrlTyping(false)}
        hint={addressHint} />
      {!openAI && !autoAuth && authField}
      <KeyField field="api_key" error={shownProblem("api_key")} label={isNew || !old?.has_key ? "API Key" : t("settings-providerwizard.key_keep")} value={f.api_key} onChange={set("api_key")} placeholder={old?.has_key ? t("settings-providerwizard.key_set") : "sk-…"} hint={f.key_by_reference ? undefined : t("settings-providerwizard.key_hint")}
        byReference={f.key_by_reference} stored={old?.key_reference}
        onByReference={keyRefs ? (on) => setF((x) => ({ ...x, key_by_reference: on, api_key: "" })) : undefined} />
      {f.kind === "api" && (
        <Labelled htmlFor={viaId} label={t("settings-providerwizard.via")} hint={t("settings-providerwizard.via_hint")}>
          <Select id={viaId} value={f.via_machine} onChange={set("via_machine")} aria-label={t("settings-providerwizard.via")} className="w-full"
            options={[
              { value: "", label: t("settings-providerwizard.via_hub") },
              ...machines.map((m) => ({ value: m.id, label: m.name || m.id })),
              ...(f.via_machine && !machines.some((m) => m.id === f.via_machine) ? [{ value: f.via_machine, label: f.via_machine }] : []),
            ]} />
        </Labelled>
      )}
      <RequestHeaders f={f} setF={setF} hadHeaders={!!old?.has_headers} savedNames={old?.header_names} error={f.headers_touched ? headersProblem(f.headers) : ""} />
      <div className="flex flex-col gap-2 rounded-card bg-inset p-3 shadow-hairline">
        <div className="flex flex-wrap items-center gap-2">
          <input value={probeModel} onChange={(e) => setProbeModel(e.target.value)} placeholder={model || t("settings-providerwizard.test_model")} aria-label={t("settings-providerwizard.test_model")} autoComplete="off" spellCheck={false}
            className={cx(FIELD, "h-8 w-full min-w-0 px-2.5 font-mono text-[12.5px] sm:w-auto sm:flex-1")} />
          <Button tone="secondary" icon="run" busy={testing} disabled={!canProbe} onClick={testByHand}>
            {t("settings-providerwizard.test")}
          </Button>
          <Button tone="secondary" icon="download" busy={discovering} disabled={!canProbe} onClick={() => void runDiscover()}>
            {t("settings-providerwizard.discover")}
          </Button>
        </div>
        <p className="text-[11px] text-ink-3">{hasLegacyChat ? t("settings-providerwizard.chat_probe_legacy") : referencePending(f) ? t("settings-providerfields.reference_saved") : model ? t("settings-providerwizard.test_cost_current", { model }) : t("settings-providerwizard.test_cost")}</p>
        {!hasLegacyChat && (
          <ConnectStatus
            discovering={discovering}
            found={found}
            testing={testing}
            test={test}
            waiting={waiting}
            onRetryFetch={() => void runDiscover(found?.check)}
            onRetryTest={testByHand}
            onChooseModels={next}
            auth={authInMore && <AuthLine f={f} onChange={more ? undefined : () => ((revealAuth.current = true), setMore(true))} />}
          />
        )}
      </div>
      {(idInMore || authInMore) && (
        <div ref={moreRef}>
          <Disclosure title={t("settings-providerwizard.more_options")} open={more} onToggle={() => setMore((o) => !o)}
            badge={more ? undefined : idInMore && authInMore ? t("settings-providerwizard.more_options_badge_auth") : authInMore ? t("settings-providerwizard.auth") : t("settings-providerwizard.startup_id")}>
            {authInMore && <div ref={authRef}>{authField}</div>}
            {idInMore && idField}
          </Disclosure>
        </div>
      )}
    </div>
  );
}

/** The Connect step's check: the connection test, the sign-in method, then what fetching the models found (it runs
 *  first; its line offers "Choose models", the next step, where they are checked). A failure says the hub's own words
 *  and offers Retry, like a preset's key test (KeyTestStatus). */
function ConnectStatus({ discovering, found, testing, test, waiting, onRetryFetch, onRetryTest, onChooseModels, auth }: {
  discovering: boolean;
  found: FoundModels | null;
  testing: boolean;
  test: TestResult | null;
  /** Nothing ran yet: "wait" the address and key are in and the check starts when typing stops; "leave" it starts once
   *  the address being typed is left; "hint" it will once they are in. */
  waiting: "wait" | "leave" | "hint" | null;
  /** Fetches again, and tests too when the failed fetch was the step's check. */
  onRetryFetch: () => void;
  onRetryTest: () => void;
  /** Goes on to "Choose models", like Next: offered on the line of the models found. */
  onChooseModels?: () => void;
  /** The line naming how the gateway signs in (AuthLine), shown whether or not anything ran. */
  auth?: React.ReactNode;
}) {
  if (!discovering && !found && !testing && !test) {
    const line = waiting === "wait" ? t("settings-providerwizard.check_wait") : waiting === "leave" ? t("settings-providerwizard.check_leave_url") : t("settings-providerwizard.check_hint");
    return (
      <>
        {waiting && <p className="text-[11.5px] leading-relaxed text-ink-3">{line}</p>}
        {auth}
      </>
    );
  }
  return (
    <>
      {testing
        ? <BusyLine>{t("settings-providerwizard.testing")}</BusyLine>
        : test && (
            <div role="status" className={cx("flex items-start gap-1.5 text-[12px]", test.ok ? "text-green" : "text-red")}>
              <Icon name={test.ok ? "check" : "warning"} size={12} className="mt-0.5 shrink-0" />
              <span className="min-w-0 flex-1 break-words">{testText(test)}</span>
              {!test.ok && <LineAction onClick={onRetryTest}>{t("settings-providerwizard.retry")}</LineAction>}
            </div>
          )}
      {auth}
      {discovering
        ? <BusyLine>{t("settings-providerwizard.discovering")}</BusyLine>
        : found && (
            <div role="status" className={cx("flex items-start gap-1.5 text-[12px]", found.error ? "text-orange" : "text-ink-2")}>
              <span className="min-w-0 flex-1 break-words">
                {found.error ? t("settings-providerwizard.discover_failed", { error: found.error }) : t("settings-providerwizard.discover_found", { count: found.n })}
              </span>
              {found.error && <LineAction onClick={onRetryFetch}>{t("settings-providerwizard.retry")}</LineAction>}
              {!found.error && found.n > 0 && onChooseModels && (
                <LineAction onClick={onChooseModels}>{t("settings-providerwizard.step_models")}</LineAction>
              )}
            </div>
          )}
    </>
  );
}

/** The Connect step's line naming how the gateway signs in (#5329): what the check found while Automatic, or the
 *  method chosen (a saved provider's, or one picked by hand); nothing while Automatic has found nothing yet. "Change"
 *  opens "More options", where it is chosen (absent once that is open). */
function AuthLine({ f, onChange }: { f: ProviderForm; onChange?: () => void }) {
  const method = chosenAuth(f);
  if (!method) return null;
  const name = authLabel(method);
  return (
    <div className="flex items-start gap-1.5 text-[12px] text-ink-2">
      <span className="min-w-0 flex-1 break-words">
        {f.auth === "auto" ? t("settings-providerwizard.auth_found", { method: name }) : t("settings-providerwizard.auth_current", { method: name })}
      </span>
      {onChange && <LineAction onClick={onChange}>{t("settings-providerwizard.auth_change")}</LineAction>}
    </div>
  );
}

function RequestHeaders({ f, setF, hadHeaders, savedNames, error }: {
  f: ProviderForm;
  setF: React.Dispatch<React.SetStateAction<ProviderForm>>;
  hadHeaders: boolean;
  savedNames?: string[];
  error?: string;
}) {
  const names = hadHeaders && !f.headers_touched && savedNames?.length ? t("settings-providerwizard.headers_names", { names: savedNames.join(", ") }) : "";
  return (
    <SecretField
      field="headers"
      label={t("settings-providerwizard.headers")}
      multiline
      value={f.headers}
      onChange={(v) => setF((x) => ({ ...x, headers: v, headers_touched: true }))}
      placeholder={hadHeaders && !f.headers_touched ? t("settings-providerwizard.headers_set") : t("settings-providerwizard.headers_placeholder")}
      error={error || undefined}
      hint={
        <span className="flex flex-col gap-1">
          <span>{t(`settings-providerwizard.${headerRuntimeHint(f)}`)}</span>
          <span>{t("settings-providerwizard.headers_hint")}</span>
          {names && <span>{names}</span>}
          {hadHeaders && !f.headers_touched ? (
            <button type="button" onClick={() => setF((x) => ({ ...x, headers: "", headers_touched: true }))} className="touch-hit self-start text-red hover:underline">
              {t("settings-providerwizard.headers_clear")}
            </button>
          ) : f.headers_touched && hadHeaders && !f.headers.trim() ? (
            <span>{t("settings-providerwizard.headers_cleared")}</span>
          ) : null}
        </span>
      }
    />
  );
}
