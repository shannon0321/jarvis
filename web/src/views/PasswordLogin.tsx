import { useEffect, useState } from "react";
import { t } from "../i18n";
import { ApiError, setPairedToken } from "../lib/api";
import { deviceName } from "../lib/auth";
import { loginWithAdminPassword, loginWithPassword } from "../lib/password";
import { Button, IconButton } from "../ui/atoms";
import { Icon } from "../ui/icons";

type Props = {
  method: "admin" | "connection";
  notice: string;
  busy: boolean;
  disabled: boolean;
  onBusy: (value: boolean) => void;
  onDone: () => void;
};

export function PasswordLogin({ method, notice, busy, disabled, onBusy, onDone }: Props) {
  const [password, setPassword] = useState("");
  const [visible, setVisible] = useState(false);
  const [error, setError] = useState(notice);
  const [until, setUntil] = useState(0);
  const [now, setNow] = useState(0);
  const seconds = Math.max(0, Math.ceil((until - now) / 1000));
  const admin = method === "admin";
  const label = t(admin ? "login.admin_password" : "password.connection_password");

  useEffect(() => {
    if (!until) return;
    const timer = window.setInterval(() => {
      const current = Date.now();
      setNow(current);
      if (current >= until) setUntil(0);
    }, 1000);
    return () => window.clearInterval(timer);
  }, [until]);

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    if (disabled || seconds || !password) return;
    setError("");
    onBusy(true);
    setPassword("");
    setVisible(false);
    try {
      const result = await (admin ? loginWithAdminPassword(password, deviceName()) : loginWithPassword(password));
      if (!result.token?.startsWith("jd_") || !result.id) throw new Error(t("password.invalid_result"));
      setPairedToken(result.token, result.id);
      onDone();
    } catch (err) {
      if (err instanceof ApiError && err.status === 429) {
        const delay = Number(err.body.retry_after);
        if (Number.isSafeInteger(delay) && delay > 0) {
          const current = Date.now();
          setNow(current);
          setUntil(current + delay * 1000);
        } else setError(t("login.later"));
      } else if (err instanceof ApiError && err.code === "not_set") {
        setError(t("login.no_password"));
      } else if (err instanceof ApiError && err.code === "bad_password") {
        setError(t("login.incorrect"));
      } else {
        setError(t(admin ? "login.retry" : "login.connection_failed"));
      }
    } finally {
      onBusy(false);
    }
  }

  return (
    <form onSubmit={submit} aria-label={label} className="rounded-card bg-surface p-2 shadow-card">
      <div className="flex items-center gap-2 rounded-control bg-inset pl-3 pr-1 shadow-hairline focus-within:ring-1 focus-within:ring-line-strong">
        <Icon name="lock" size={17} className="shrink-0 text-ink-2" />
        <input autoFocus type={visible ? "text" : "password"} value={password}
          onChange={(e) => { setPassword(e.target.value); setError(""); }}
          aria-label={label} aria-describedby="login-password-error" placeholder={label}
          autoComplete="current-password" autoCapitalize="off" spellCheck={false} readOnly={busy}
          className="h-8 pointer-coarse:min-h-11 min-w-0 flex-1 bg-transparent text-base text-ink outline-none placeholder:text-ink-3" />
        <IconButton icon={visible ? "eyeOff" : "eye"} iconSize={18} className="pointer-coarse:min-h-11 pointer-coarse:min-w-11" disabled={busy}
          label={t(visible ? "login.hide_password" : "login.show_password")} onClick={() => setVisible(!visible)} />
      </div>
      <Button type="submit" tone="primary" busy={busy} disabled={disabled || !password || seconds > 0} className="mt-2 w-full">
        {t(admin ? "login.password_sign_in" : "login.sign_in")}
      </Button>
      <p role="alert" id="login-password-error" className="mt-2 px-2 pb-1 text-center text-meta leading-relaxed text-red empty:hidden">
        {seconds > 0 ? t("login.retry_after", { seconds }) : error}
      </p>
    </form>
  );
}
