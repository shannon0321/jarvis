import { screenTarget } from "./screen/screen";
import { takeImportLinkOnStart } from "./lib/import-link";
import { initI18n, startI18n } from "./i18n";
import "./styles.css";
import { logCaughtError } from "./lib/caught-error";
import { onPreloadError } from "./lib/chunk-error";

window.addEventListener("vite:preloadError", onPreloadError);

// A provider import link (#5420) may hold a key: out of the address bar before the page waits for anything, the
// language's strings or App (lib/import-link.ts). Any other fragment stays, so a sign-in link's `#token=` still signs in.
takeImportLinkOnStart();

// The language's catalog loads before the rest of the app: their modules call t as they load.
// The build waits only for the first screen's part of it, as its lazy imports wait for the rest; the dev server's do not.
// React and the PWA helper say no t(), so they load alongside it rather than after it.
// An overlay's history entry a reload left behind goes before the app reads the address (lib/back-close.ts, #5134).
const [, { StrictMode, createElement }, { createRoot }, { startPWA }] = await Promise.all([
  import.meta.env.DEV ? initI18n() : startI18n(),
  import("react"),
  import("react-dom/client"),
  import("./lib/pwa"),
  import("./lib/back-close").then((m) => m.settleOverlayEntry()),
]);

startPWA();

// The live screen (/screen/<machine>) is a page of its own: no sign-in flow, no sidebar, and noVNC loads only there.
const target = screenTarget(window.location.pathname);
// a crash a boundary catches is logged with its component stack (lib/caught-error.ts)
const root = createRoot(document.getElementById("root")!, { onCaughtError: logCaughtError });
if (target) {
  const { ScreenView } = await import("./screen/ScreenView");
  root.render(createElement(StrictMode, null, createElement(ScreenView, { target })));
} else {
  // Error reports start with the app: they go out only if the hub's hello has the feature.
  const [{ AppRoot }] = await Promise.all([import("./app-root"), import("./lib/error-reports-start")]);
  root.render(createElement(StrictMode, null, createElement(AppRoot)));
  // An open page picks up a new build (lib/new-version.ts) and a language another tab picked (lib/language-sync.ts): by
  // itself when idle, else a toast that stays.
  const [{ startNewVersion }, { startLanguageSync }, { toast }, { t }] = await Promise.all([import("./lib/new-version"), import("./lib/language-sync"), import("./ui/atoms"), import("./i18n")]);
  startNewVersion((reloadNow) => toast(t("app.new_version"), "info", { label: t("app.new_version_reload"), run: reloadNow, sticky: true }));
  startLanguageSync();
}
