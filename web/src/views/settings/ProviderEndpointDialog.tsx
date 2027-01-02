// Reusable ProviderEndpoint editor: create or update Base URL, protocol, auth, API key, headers, transport, and models
// once for every CLI binding that shares the endpoint.
import { useState } from "react";
import { t } from "../../i18n";
import { errorText } from "../../lib/api";
import {
  createProviderEndpoint,
  FALLBACK_PROTOCOLS,
  normalizeProtocolId,
  parseValidationIssues,
  protocolAuthSchemes,
  protocolLabel,
  updateProviderEndpoint,
  type EndpointSpec,
  type EndpointWriteInput,
  type ProtocolID,
  type ProtocolSummary,
  type ValidationIssue,
} from "../../lib/harness-descriptors";
import { authLabel, headersProblem, hostOf, names, type AuthMethod } from "../../lib/providers";
import { Button, Dialog, toast } from "../../ui/atoms";
import { Notice } from "../../ui/ErrorNotice";
import { Segmented } from "../assistant/parts";
import { Disclosure, Labelled, SecretField, TextField } from "./ProviderFields";

const NON_NEG_INT = /^\d+$/;

interface ProviderEndpointDialogProps {
  open: boolean;
  endpoint: EndpointSpec | "new" | null;
  protocols?: readonly ProtocolSummary[];
  onClose: () => void;
  onSaved: () => void;
}

export function ProviderEndpointDialog(props: ProviderEndpointDialogProps) {
  const { endpoint } = props;
  const [opening, setOpening] = useState({ endpoint, id: 0 });
  if (endpoint !== opening.endpoint) {
    setOpening({ endpoint, id: endpoint === null ? opening.id : opening.id + 1 });
  }
  return <ProviderEndpointEditor key={opening.id} {...props} />;
}

function ProviderEndpointEditor({ open: isOpen, endpoint, protocols = FALLBACK_PROTOCOLS, onClose, onSaved }: ProviderEndpointDialogProps) {
  const open = isOpen && endpoint !== null;
  const isNew = endpoint === "new";
  const old = endpoint === "new" ? null : endpoint;

  const [displayName, setDisplayName] = useState(old?.display_name ?? "");
  const [baseUrl, setBaseUrl] = useState(old?.base_url ?? "");
  const [protocol, setProtocol] = useState<ProtocolID>(old?.protocol || "openai_responses");
  const [auth, setAuth] = useState<AuthMethod>(() => (old?.auth === "api_key" || old?.auth === "bearer" ? old.auth : "bearer"));
  const [apiKey, setApiKey] = useState("");
  const [headers, setHeaders] = useState("");
  const [headersTouched, setHeadersTouched] = useState(false);
  const [modelsText, setModelsText] = useState((old?.models ?? []).map((m) => m.id).join("\n"));
  const [proxy, setProxy] = useState(old?.proxy ?? "");
  const [noProxy, setNoProxy] = useState(old?.no_proxy ?? "");
  const [timeoutMs, setTimeoutMs] = useState(old?.timeout_ms ? String(old.timeout_ms) : "");
  const [advancedOpen, setAdvancedOpen] = useState(false);
  const [edited, setEdited] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [issues, setIssues] = useState<ValidationIssue[]>([]);

  const authSchemes = protocolAuthSchemes(protocol, protocols);
  const showAuth = authSchemes.length > 1;
  const normProtocol = normalizeProtocolId(protocol);

  const fieldError = (field: string): string | undefined => {
    const hit = issues.find((iss) => iss.field === field || iss.field.startsWith(`${field}[`));
    if (!hit) return undefined;
    return hit.hint ? `${hit.message} ${hit.hint}` : hit.message;
  };
  const visibleInline = new Set(["display_name", "base_url", "protocol", "api_key", "headers", "models"]);
  if (showAuth) visibleInline.add("auth");
  if (advancedOpen) {
    visibleInline.add("proxy");
    visibleInline.add("timeout_ms");
  }
  const generalIssues = issues.filter((iss) => !iss.field || !visibleInline.has(iss.field.replace(/\[\d+\].*$/, "")));
  const localHeaderErr = headersTouched ? headersProblem(headers) : "";
  const localTimeoutErr = timeoutMs.trim() && !NON_NEG_INT.test(timeoutMs.trim()) ? t("lib-providers.timeout_int") : "";
  const canSave = !busy && !!baseUrl.trim() && !localHeaderErr && !localTimeoutErr;

  async function save() {
    if (!canSave) return;
    setBusy(true);
    setError("");
    setIssues([]);
    try {
      const existingById = new Map((old?.models ?? []).map((m) => [m.id, m]));
      const parsedIds = [...new Set(modelsText.split(/[\n,]+/).map((s) => s.trim()).filter(Boolean))];
      const models = parsedIds.map((id) => existingById.get(id) ?? { id });
      const body: EndpointWriteInput = {
        display_name: displayName.trim(),
        base_url: baseUrl.trim(),
        protocol,
        models,
      };
      if (showAuth) body.auth = auth;
      if (apiKey.trim()) body.api_key = apiKey.trim();
      if (headersTouched) body.headers = headers.trim();
      if (proxy.trim() !== (old?.proxy ?? "")) body.proxy = proxy.trim();
      if (noProxy.trim() !== (old?.no_proxy ?? "")) body.no_proxy = noProxy.trim();
      if (timeoutMs.trim() !== (old?.timeout_ms ? String(old.timeout_ms) : "")) {
        body.timeout_ms = timeoutMs.trim() ? Number(timeoutMs.trim()) : 0;
      }

      const saved = old
        ? await updateProviderEndpoint(old.id, body)
        : await createProviderEndpoint(body);
      const label = saved.display_name || hostOf(saved.base_url) || saved.id;
      toast(t(isNew ? "settings-providerwizard.endpoint_added" : "settings-providerwizard.endpoint_saved", { name: label }), "ok");
      onSaved();
      onClose();
    } catch (e) {
      const parsed = parseValidationIssues(e);
      if (parsed.length) {
        setIssues(parsed);
        if (parsed.some((i) => i.field === "proxy" || i.field === "timeout_ms")) setAdvancedOpen(true);
      } else {
        setError(errorText(e));
      }
    } finally {
      setBusy(false);
    }
  }

  const title = isNew
    ? t("settings-providerwizard.endpoint_dialog_new")
    : t("settings-providerwizard.endpoint_dialog_edit", { name: old?.display_name || hostOf(old?.base_url) || old?.id || "" });

  return (
    <Dialog
      open={open}
      onClose={onClose}
      held={edited}
      width={520}
      title={title}
      footer={
        <>
          <Button tone="quiet" onClick={onClose}>{t("common.cancel")}</Button>
          <span className="flex-1" />
          <Button tone="primary" busy={busy} disabled={!canSave} onClick={() => void save()}>{t("common.save")}</Button>
        </>
      }
    >
      <form
        className="flex flex-col gap-3"
        onChange={() => { setEdited(true); setError(""); setIssues([]); }}
        onSubmit={(e) => { e.preventDefault(); void save(); }}
      >
        {old?.bindings?.length ? (
          <p className="rounded-card bg-inset px-3 py-2 text-label leading-relaxed text-ink-2 shadow-hairline">
            {t("settings-providerwizard.endpoint_dialog_shared_note", { names: names(old.bindings) })}
          </p>
        ) : null}

        <TextField
          field="display_name"
          label={t("settings-providerwizard.display_name")}
          value={displayName}
          onChange={setDisplayName}
          placeholder={hostOf(baseUrl) || t("settings-providerwizard.display_name_placeholder")}
          error={fieldError("display_name")}
        />

        <Labelled label={t("settings-providerwizard.api_protocol")} error={fieldError("protocol")}>
          <Segmented<ProtocolID>
            wrap
            label={t("settings-providerwizard.api_protocol")}
            value={protocol}
            onChange={(p) => { setEdited(true); setError(""); setIssues([]); setProtocol(p); }}
            options={protocols.map((p) => ({ v: p.id, label: protocolLabel(p.id, protocols) }))}
          />
        </Labelled>

        {showAuth && (
          <Labelled
            label={t("settings-providerwizard.auth")}
            error={fieldError("auth")}
            hint={auth === "bearer"
              ? t("settings-providerwizard.auth_bearer_hint")
              : normProtocol === "google_genai"
                ? t("settings-providerwizard.auth_key_hint_genai")
                : t("settings-providerwizard.auth_key_hint")}
          >
            <Segmented<AuthMethod>
              label={t("settings-providerwizard.auth")}
              value={auth}
              onChange={(a) => { setEdited(true); setError(""); setIssues([]); setAuth(a); }}
              options={authSchemes.map((s) => ({ v: s, label: authLabel(s) }))}
            />
          </Labelled>
        )}

        <TextField
          field="base_url"
          label={t("settings-providerwizard.base_url")}
          value={baseUrl}
          onChange={setBaseUrl}
          mono
          inputMode="url"
          placeholder="https://…"
          error={fieldError("base_url")}
        />

        <SecretField
          field="api_key"
          label={isNew || !old?.has_key ? "API Key" : t("settings-providerwizard.key_keep")}
          value={apiKey}
          onChange={setApiKey}
          placeholder={old?.has_key ? t("settings-providerwizard.key_set") : "sk-…"}
          hint={t("settings-providerwizard.key_hint")}
          error={fieldError("api_key")}
        />

        <SecretField
          field="headers"
          label={t("settings-providerwizard.headers")}
          multiline
          value={headers}
          onChange={(v) => { setHeaders(v); setHeadersTouched(true); }}
          placeholder={old?.has_headers && !headersTouched ? t("settings-providerwizard.headers_set") : t("settings-providerwizard.headers_placeholder")}
          error={fieldError("headers") ?? (localHeaderErr || undefined)}
          hint={
            <span className="flex flex-col gap-1">
              <span>{t("settings-providerwizard.headers_hint")}</span>
              {old?.has_headers && !headersTouched && old.header_names?.length ? (
                <span>{t("settings-providerwizard.headers_names", { names: old.header_names.join(", ") })}</span>
              ) : null}
              {old?.has_headers && !headersTouched ? (
                <button type="button" onClick={() => { setHeaders(""); setHeadersTouched(true); setEdited(true); }} className="touch-hit self-start text-red hover:underline">
                  {t("settings-providerwizard.headers_clear")}
                </button>
              ) : null}
            </span>
          }
        />

        <Labelled label={t("settings-providerwizard.endpoint_models_label")} hint={t("settings-providerwizard.endpoint_models_hint")} error={fieldError("models")}>
          <textarea
            rows={3}
            value={modelsText}
            onChange={(e) => setModelsText(e.target.value)}
            placeholder="model-a&#10;model-b"
            spellCheck={false}
            className="w-full rounded-control bg-field px-2.5 py-2 font-mono text-label text-ink shadow-inset-field outline-none placeholder:text-ink-3 focus:shadow-[inset_0_0_0_1px_var(--accent)]"
          />
        </Labelled>

        <Disclosure title={t("settings-providerwizard.advanced")} open={advancedOpen} onToggle={() => setAdvancedOpen((o) => !o)}>
          <div className="grid gap-3 sm:grid-cols-2">
            <TextField label={t("settings-providerwizard.proxy")} value={proxy} onChange={setProxy} mono placeholder="http://127.0.0.1:7890" error={fieldError("proxy")} />
            <TextField label="NO_PROXY" value={noProxy} onChange={setNoProxy} mono placeholder="localhost,127.0.0.1" />
            <TextField label={t("settings-providerwizard.timeout")} value={timeoutMs} onChange={setTimeoutMs} mono inputMode="numeric" placeholder="3000000" error={fieldError("timeout_ms") ?? (localTimeoutErr || undefined)} />
          </div>
        </Disclosure>

        {generalIssues.length > 0 && (
          <Notice
            role="alert"
            compact
            tone="danger"
            message={
              <ul className="flex flex-col gap-1">
                {generalIssues.map((iss, idx) => (
                  <li key={`${iss.field}-${iss.code}-${idx}`} className="text-label">
                    {iss.field ? <span className="font-mono text-ink">{iss.field}: </span> : null}
                    <span>{iss.message}</span>
                    {iss.hint ? <span className="block text-ink-3">{iss.hint}</span> : null}
                  </li>
                ))}
              </ul>
            }
          />
        )}
        {error && <p role="alert" className="text-label text-red">{error}</p>}
        <button type="submit" hidden />
      </form>
    </Dialog>
  );
}
