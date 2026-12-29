import { useEffect, useState } from "react";
import { ApiError } from "../lib/api";
import { pair } from "../lib/auth";
import { here, rememberHub } from "../lib/hubs";
import { Button, cx, Spinner } from "../ui/atoms";
import { AppMark } from "../ui/AppMark";
import { Icon } from "../ui/icons";
import { OtherHubs } from "./Hubs";
import { t } from "../i18n";
import { tRich } from "../i18n/rich";
import type { BrowserLoginState } from "../lib/types";
import { browserLoginState } from "../lib/password";
import { PasswordLogin } from "./PasswordLogin";

type Method = "admin" | "connection" | "link";

const code = "whitespace-nowrap rounded-chip bg-field px-1 py-0.5 font-mono text-submeta text-ink-2 shadow-hairline";
// what went wrong, under the button of the form it came from (the link's, or the master key's)
const formError = "text-center text-meta text-red";

export function Login({ onDone, error: linkError = "" }: { onDone: () => void; error?: string }) {
  const [state, setState] = useState<BrowserLoginState>();
  const [method, setMethod] = useState<Method>();
  useEffect(() => {
    let live = true;
    browserLoginState().then((methods) => {
      if (!live) return;
      setState(methods);
      setMethod(methods.password_login_enabled ? "admin" : "link");
    }, () => { if (live) setMethod("link"); });
    return () => { live = false; };
  }, []);
  const [link, setLink] = useState("");
  const [master, setMaster] = useState("");
  const [busy, setBusy] = useState<"" | "link" | "master" | "password">("");
  // A failed sign-in from a deep link reports its error on the initial form.
  const [error, setError] = useState(linkError);
  const [masterError, setMasterError] = useState("");
  const [panel, setPanel] = useState<"help" | "advanced" | null>(null);
  useEffect(() => void rememberHub(here()), []);

  const submit = (from: "link" | "master") => async (e: React.FormEvent) => {
    e.preventDefault();
    const tok = (from === "link" ? link : master).trim();
    if (!tok || busy) return;
    setBusy(from);
    const fail = from === "link" ? setError : setMasterError;
    fail("");
    try {
      await pair(tok);
      onDone();
    } catch (err) {
      const invalid = (err instanceof ApiError && err.status === 401) || (err instanceof Error && err.message === "invalid token");
      fail(invalid ? t(from === "link" ? "login.invalid_link" : "login.invalid_token") : t("login.retry"));
    } finally {
      setBusy("");
    }
  };

  const field = "flex h-8 pointer-coarse:min-h-11 items-center gap-2 rounded-control bg-inset px-3 shadow-hairline focus-within:shadow-[0_0_0_1px_var(--line-strong)]";
  const input = "min-w-0 flex-1 bg-transparent text-base text-ink outline-none placeholder:font-sans placeholder:text-ink-3";

  if (!method) return <div className="flex min-h-full items-center justify-center bg-page"><Spinner /></div>;

  const choose = (next: Method) => {
    setMethod(next);
    setPanel(null);
    setMaster("");
    setMasterError("");
    setError("");
  };
  const option = "inline-flex h-8 pointer-coarse:min-h-11 items-center justify-center gap-1.5 rounded-control px-3 text-meta font-medium text-ink-2 enabled:hover:bg-hover enabled:hover:text-ink";

  return (
    <div className="flex min-h-full items-center justify-center bg-page px-5 py-10">
      <div className="w-full max-w-[380px]">
        <header className="mb-7 flex flex-col items-center gap-4 text-center">
          <AppMark size={96} />
          <h1 id="login-title" className="text-2xl font-semibold tracking-tight text-ink">{t("login.title")}</h1>
        </header>

        {method !== "link" ? (
          <PasswordLogin key={method} method={method} onDone={onDone} notice={error}
            busy={busy === "password"} disabled={busy !== ""} onBusy={(value) => setBusy(value ? "password" : "")} />
        ) : <div className="rounded-card bg-surface shadow-card">
          <form onSubmit={submit("link")} aria-labelledby="login-title" className="p-2">
            <div className="flex items-center gap-2">
              <label className={cx(field, "min-w-0 flex-1")}>
                <Icon name="link" size={14} className="text-ink-3" />
                <input
                  autoFocus
                  type="text"
                  value={link}
                  onChange={(e) => {
                    setLink(e.target.value);
                    setError("");
                  }}
                  placeholder={t("login.link_placeholder")}
                  aria-label={t("login.link_placeholder")}
                  aria-describedby="login-link-error"
                  autoComplete="off"
                  autoCapitalize="off"
                  spellCheck={false}
                  className={input}
                />
              </label>
              <Button type="submit" tone="primary" disabled={!link.trim() || busy !== ""} aria-label={t("login.sign_in")} title={t("login.sign_in")} className="w-8 !p-0 pointer-coarse:min-h-11 pointer-coarse:min-w-11">
                {busy === "link" ? <Spinner /> : <Icon name="arrowRight" size={20} />}
              </Button>
            </div>
            <p id="login-link-error" className={`mt-2 empty:hidden ${formError}`} role="alert">{error}</p>
          </form>
        </div>}
        {state?.password_login_enabled === false && method === "link" && (
          <p className="mt-3 text-center text-meta leading-relaxed text-ink-2">{t("login.no_password")}</p>
        )}
        <div className="mt-4 flex flex-wrap items-center justify-center gap-x-1">
          {method !== "admin" && state?.password_login_enabled && (
            <button type="button" className={option} disabled={!!busy} onClick={() => choose("admin")}>
              <Icon name="lock" size={15} />{t("login.password_sign_in")}
            </button>
          )}
          {method !== "link" ? (
            <button type="button" className={option} disabled={!!busy} onClick={() => choose("link")}>
              <Icon name="link" size={15} />{t("login.password_pairing")}
            </button>
          ) : (
            <button type="button" className={cx(option, panel === "help" && "bg-field")} title={t("login.get_link")}
              aria-controls="login-help" aria-expanded={panel === "help"} onClick={() => setPanel(panel === "help" ? null : "help")}>
              <Icon name="info" size={15} />{t("login.help_short")}
            </button>
          )}
          {method !== "connection" && state?.connection_password_enabled && (
            <button type="button" className={option} disabled={!!busy} onClick={() => choose("connection")}>
              {t("password.connection_password")}
            </button>
          )}
          <button type="button" className={cx(option, panel === "advanced" && "bg-field")} title={t("login.advanced")}
            aria-controls="login-advanced" aria-expanded={panel === "advanced"} disabled={!!busy}
            onClick={() => setPanel(panel === "advanced" ? null : "advanced")}>
            <Icon name="key" size={15} />{t("login.key_short")}
          </button>
        </div>
        <div id="login-help" hidden={panel !== "help"} className="mt-4 rounded-card bg-surface p-4 text-meta text-ink-2 shadow-card">
          <h2 className="mb-2 font-semibold text-ink">{t("login.get_link")}</h2>
          <ol className="list-decimal space-y-2 pb-2 pl-5 text-meta leading-relaxed text-ink-2">
            <li>{tRich("login.phone_step_open", { path: <strong className="font-medium text-ink">{t("login.phone_path")}</strong> })}</li>
            <li>{t("login.phone_step_copy")}</li>
          </ol>
          <p className="pb-3 text-meta leading-relaxed text-ink-2">{t("login.phone_step_scan")}</p>
          <p className="mb-3">{t("login.credential_note")}</p>
          <details>
            <summary className="cursor-pointer py-2">{t("login.no_hub")}</summary>
            <div className="space-y-1.5 px-3 pb-2 text-label leading-relaxed text-ink-2">
              <p>{t("login.no_hub_what")}</p>
              <p>{t("login.no_hub_yours")}</p>
              <p>{t("login.no_hub_others")}</p>
            </div>
          </details>
        </div>
        <div id="login-advanced" hidden={panel !== "advanced"} className="mt-4 rounded-card bg-surface p-3 shadow-card">
          <form onSubmit={submit("master")} aria-label={t("login.connect")} className="px-3 pb-2">
            <p className="flex items-start gap-1.5 text-label leading-relaxed text-ink-2">
              <Icon name="warning" size={13} className="mt-0.5 shrink-0 text-orange" />
              <span>{t("login.master_warning")}</span>
            </p>
            <p className="mt-1.5 text-submeta leading-[1.9] text-ink-3">
              {tRich("login.master_where", {
                pair: <code className={code}>personad hub pair --legacy</code>,
              })}
            </p>
            <div className="mt-2 rounded-card bg-surface p-1.5 shadow-card">
              <label className={field}>
                <Icon name="key" size={14} className="text-ink-3" />
                <input
                  type="password"
                  value={master}
                  onChange={(e) => {
                    setMaster(e.target.value);
                    setMasterError("");
                  }}
                  placeholder={t("login.master_placeholder")}
                  aria-label={t("login.master_placeholder")}
                  autoComplete="off"
                  className={input}
                />
              </label>
              <Button type="submit" tone="secondary" disabled={!master.trim() || busy !== ""} className="mt-1.5 w-full pointer-coarse:min-h-11">
                {busy === "master" ? <Spinner /> : t("login.connect")}
              </Button>
            </div>
            <p className={`mt-2 empty:hidden ${formError}`} role="alert">
              {masterError}
            </p>
          </form>
        </div>
        <OtherHubs />
      </div>
    </div>
  );
}
