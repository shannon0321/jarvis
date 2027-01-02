import { Select } from "../../ui/Select";
import { useEffect, useId, useRef, type Dispatch, type ReactNode, type SetStateAction } from "react";
import {
  effectiveProtocolFor,
  endpointUrlForProtocol,
  harnessHeadersRuntimeText,
  legacyApiFromProtocol,
  protocolLabel,
  type EndpointSpec,
  type HarnessDescriptor,
  type ProtocolID,
  type ProtocolSummary,
} from "../../lib/harness-descriptors";
import { launcherNameProblem, displayNameProblem } from "../../lib/launcher-presets";
import { asksAuth, authLabel, chosenAuth, fallbackTitle, headersProblem, hostOf, referencePending, testText, type ConnectField, type ProviderForm, type ProviderView, type TestResult } from "../../lib/providers";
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
  descriptor: HarnessDescriptor;
  protocols: readonly ProtocolSummary[];
  boundEndpoint: EndpointSpec | null;
  onDetachEndpoint: () => void;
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
  serverFieldError: (field: string) => string | undefined;
  hasLegacyChat: boolean;
  probes: ReturnType<typeof useGatewayProbes>;
  next: () => void;
};

export function ProviderWizardConnect({
  f, setF, set, descriptor, protocols, boundEndpoint, onDetachEndpoint, kindField, addressHint, old, autoAuth, autoName, keyRefs, machines, more, setMore, flagged, shownProblem, serverFieldError,
  hasLegacyChat, probes, next,
}: ConnectProps) {
  const { probeModel, setProbeModel, model, canProbe, testing, test, discovering, found, waiting, testByHand, runDiscover, setUrlTyping } = probes;
  const isNew = !old;
  const reusingEndpoint = boundEndpoint !== null;
  const activeProtocol = effectiveProtocolFor(descriptor, f.api, boundEndpoint?.base_url ?? f.base_url);
  const authSelectable = !reusingEndpoint && asksAuth(f, descriptor);
  const showProtocolPicker = descriptor.supported_protocols.length > 1 && (isNew || descriptor.kind === "cli");
  const viaId = useId();
  const modelSelectId = useId();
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
  const authInMore = autoAuth && authSelectable;
  const authField = (
    <Labelled label={t("settings-providerwizard.auth")}
      hint={f.auth === "auto"
        ? t("settings-providerwizard.auth_auto_hint")
        : f.auth === "bearer"
          ? t("settings-providerwizard.auth_bearer_hint")
          : activeProtocol === "google_genai"
            ? t("settings-providerwizard.auth_key_hint_genai")
            : t("settings-providerwizard.auth_key_hint")}>
      <Segmented<ProviderForm["auth"]> label={t("settings-providerwizard.auth")} value={f.auth} onChange={set("auth")}
        options={[...(autoAuth ? [{ v: "auto" as const, label: t("settings-providerwizard.auth_auto") }] : []), { v: "bearer", label: authLabel("bearer") }, { v: "api_key", label: authLabel("api_key") }]} />
    </Labelled>
  );
  const idField = (
    <TextField field="name" label={t("settings-providerwizard.startup_id")} value={f.name} onChange={set("name")} disabled={!isNew} mono
      placeholder={!isNew ? undefined : autoName ? t("settings-providerwizard.startup_id_auto") : t("settings-providerwizard.name_placeholder", { example: "my_gateway" })}
      error={shownProblem("name") ?? (isNew ? launcherNameProblem(f.name) : undefined)} hint={isNew ? t("settings-providerwizard.startup_id_hint") : t("settings-providerwizard.startup_id_fixed")} />
  );

  const selectableModels = f.models.filter((m) => m.id.trim());
  const checkedModelCount = f.models.filter((m) => m.checked && m.id.trim()).length;

  return (
    <div ref={fieldsRef} className="flex flex-col gap-3">
      {/* left empty, the provider shows what the placeholder says (the hub names a new one after its host) */}
      <TextField field="display_name" label={t("settings-providerwizard.display_name")} value={f.display_name} onChange={set("display_name")}
        placeholder={boundEndpoint?.display_name || fallbackTitle(f, autoName) || t("settings-providerwizard.display_name_placeholder")}
        error={serverFieldError("display_name") ?? displayNameProblem(f.display_name)} hint={t("settings-providerwizard.display_name_hint")} />
      {!idInMore && idField}
      {kindField}
      {showProtocolPicker && (
        <Labelled label={t("settings-providerwizard.api_protocol")} error={serverFieldError("protocol")}>
          <Segmented<ProtocolID>
            wrap
            label={t("settings-providerwizard.api_protocol")}
            value={activeProtocol}
            onChange={(proto) => set("api")(legacyApiFromProtocol(proto))}
            options={descriptor.supported_protocols.map((p) => ({ v: p, label: protocolLabel(p, protocols) }))}
          />
        </Labelled>
      )}
      {reusingEndpoint ? (
        <>
          <div data-bound-endpoint={boundEndpoint.id} className="flex flex-col gap-1.5 rounded-card bg-inset p-3 shadow-hairline">
            <div className="flex items-start justify-between gap-2 text-label">
              <span className="min-w-0 flex-1">
                <span className="block truncate text-meta font-medium text-ink">
                  {boundEndpoint.display_name || hostOf(boundEndpoint.base_url) || boundEndpoint.id}
                </span>
                <span className="mt-0.5 block truncate font-mono text-label text-ink-2">
                  {endpointUrlForProtocol(boundEndpoint, activeProtocol)}
                </span>
              </span>
              <LineAction className="text-accent-ink" onClick={onDetachEndpoint}>{t("settings-providerwizard.endpoint_detach")}</LineAction>
            </div>
            <p className="text-label text-ink-3">
              {[
                boundEndpoint.has_key ? t("settings-providerwizard.endpoint_reuses_key") : "",
                boundEndpoint.has_headers ? t("settings-providerwizard.endpoint_reuses_headers") : "",
                checkedModelCount ? t("lib-providers.model_count", { count: checkedModelCount }) : "",
              ].filter(Boolean).join(" · ")}
            </p>
          </div>
          {selectableModels.length > 0 && (
            <Labelled htmlFor={modelSelectId} label={t("settings-providerwizard.default_model")} error={serverFieldError("model")}>
              <Select
                id={modelSelectId}
                aria-label={t("settings-providerwizard.default_model")}
                className="w-full font-mono"
                value={f.model}
                onChange={(id) =>
                  setF((cur) => ({
                    ...cur,
                    model: id,
                    models: cur.models.map((m) => (m.id === id ? { ...m, checked: true } : m)),
                  }))
                }
                options={selectableModels.map((m) => ({ value: m.id, label: m.name ? `${m.id} (${m.name})` : m.id }))}
              />
            </Labelled>
          )}
        </>
      ) : (
        <>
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
          {authSelectable && !autoAuth && authField}
          <KeyField field="api_key" error={shownProblem("api_key")} label={isNew || !old?.has_key ? "API Key" : t("settings-providerwizard.key_keep")} value={f.api_key} onChange={set("api_key")} placeholder={old?.has_key ? t("settings-providerwizard.key_set") : "sk-…"} hint={f.key_by_reference ? undefined : t("settings-providerwizard.key_hint")}
            byReference={f.key_by_reference} stored={old?.key_reference}
            onByReference={keyRefs ? (on) => setF((x) => ({ ...x, key_by_reference: on, api_key: "" })) : undefined} />
          {f.kind === "api" && (
            <Labelled htmlFor={viaId} label={t("settings-providerwizard.via")} hint={t("settings-providerwizard.via_hint")} error={serverFieldError("via_machine")}>
              <Select id={viaId} value={f.via_machine} onChange={set("via_machine")} aria-label={t("settings-providerwizard.via")} className="w-full"
                options={[
                  { value: "", label: t("settings-providerwizard.via_hub") },
                  ...machines.map((m) => ({ value: m.id, label: m.name || m.id })),
                  ...(f.via_machine && !machines.some((m) => m.id === f.via_machine) ? [{ value: f.via_machine, label: f.via_machine }] : []),
                ]} />
            </Labelled>
          )}
          <RequestHeaders
            f={f}
            setF={setF}
            descriptor={descriptor}
            hadHeaders={!!old?.has_headers}
            savedNames={old?.header_names}
            error={serverFieldError("headers") ?? (f.headers_touched ? headersProblem(f.headers) : "")}
          />
          {descriptor.supports_model_probe !== false && (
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
          )}
        </>
      )}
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
  waiting: "wait" | "leave" | "hint" | null;
  onRetryFetch: () => void;
  onRetryTest: () => void;
  onChooseModels?: () => void;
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

function RequestHeaders({ f, setF, descriptor, hadHeaders, savedNames, error }: {
  f: ProviderForm;
  setF: React.Dispatch<React.SetStateAction<ProviderForm>>;
  descriptor: HarnessDescriptor;
  hadHeaders: boolean;
  savedNames?: string[];
  error?: string;
}) {
  const names = hadHeaders && !f.headers_touched && savedNames?.length ? t("settings-providerwizard.headers_names", { names: savedNames.join(", ") }) : "";
  const unsupportedError = !descriptor.supports_custom_headers && (f.headers_touched ? !!f.headers.trim() : hadHeaders)
    ? harnessHeadersRuntimeText(descriptor)
    : "";
  return (
    <SecretField
      field="headers"
      label={t("settings-providerwizard.headers")}
      multiline
      value={f.headers}
      onChange={(v) => setF((x) => ({ ...x, headers: v, headers_touched: true }))}
      placeholder={hadHeaders && !f.headers_touched ? t("settings-providerwizard.headers_set") : t("settings-providerwizard.headers_placeholder")}
      error={error || unsupportedError || undefined}
      hint={
        <span className="flex flex-col gap-1">
          <span>{harnessHeadersRuntimeText(descriptor)}</span>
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
