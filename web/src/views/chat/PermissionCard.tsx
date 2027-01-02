// Tool approval is not part of the chat's first screen: load the complete card with the first permission interaction,
// as CommandScreenCard does.
import { useEffect, useId, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { formatList, t } from "../../i18n";
import { alwaysScope } from "../../lib/always-scope";
import { missingPermissions, screenPath, showsScreen } from "../../lib/computer";
import type { DraftImage } from "../../lib/drafts";
import { useInspectorChat } from "../../lib/inspector-chat";
import { machineWithHub } from "../../lib/mesh";
import { roomName, usePermissionRoom } from "../../lib/rooms";
import { sendToSession } from "../../lib/outbox";
import { parseCallArgs, personaToolAddress, toolString } from "../../lib/persona-tool-address";
import { usePictureFaults } from "../../lib/picture-faults";
import { allowBody, denyBody } from "../../lib/quick-answers";
import { cardToolName } from "../../lib/turn-labels";
import type { Interaction, Machine, RoomRow } from "../../lib/types";
import { Button, cx, Kbd, SECRET_INPUT, Switch, toast } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { Chevron } from "../../ui/icons/IconTurn";
import type { ViewerAction, ViewerImage } from "../../ui/ImageViewer";
import { ImageViewer } from "../../ui/LazyImageViewer";
import { lazyOverlay } from "../../ui/LazyOverlay";
import { Markdown } from "../../ui/Markdown";
import { isLauncherApproval, permissionDetail, permissionReason, summaryExtra } from "../../lib/tool-detail";
import { DIFF_TOOLS, DiffBlocks, editDiffs } from "./ActionRow";
import { useChatCardTapGuard } from "./card-tap-guard";
import { sessionCan } from "../../lib/format";
import { getSession, useStore } from "../../lib/store";
import { InteractionCardFrame } from "./InteractionCardFrame";
import { resolve } from "./interaction-actions";
import { permissionFrom } from "./interaction-attribution";
import {
  cachedConversationItems,
  extractCoordinateAction,
  formatCoord,
  latestTurnScreenshot,
  swipeGeometry,
  validateCoordinates,
  type CoordinateAction,
  type VerifiedTarget,
} from "./permission-target";
import { useSharedTranscript } from "./transcript-share";
import { useCardKeys } from "./use-card-keys";

const TargetImageEditor = lazyOverlay(() => import("../../ui/ImageEditor").then((m) => m.ImageEditor));

// in the tray the card itself scrolls, with nothing in it that scrolls by itself
const CODE_BOX = "max-h-48 [.ck-card_&]:max-h-none overflow-auto rounded-[8px] bg-inset px-2.5 py-2 font-mono text-[11.5px] leading-[1.6] whitespace-pre-wrap text-ink-2 shadow-hairline";

// An MCP source's fields: <source>.header.<name> and <source>.env.<name>.
const isSourceField = (key: string) => /^[^.:]+\.(header|env)\./.test(key);
// The fields the manager takes a secret reference in: a source's and a launcher's reference fields. In any other,
// "op://…" would be saved as the value itself.
const takesReference = (key: string) => isSourceField(key) || /^(api|machine)_key_reference\b/.test(key);

/** Only the owner answers it: the taint fence, their tool policy or their own rule asks for them. No key allows it, and
 *  it is not handed to Main. */
export const ownerOnly = (ix: Interaction) => ix.hook_route === "ask_owner";
// A rule's or the fence's gate on a call, not the agent's own prompt: left to the computer, it refuses the call.
const isGate = (ix: Interaction) => Boolean(ix.hook_route) && !ix.agent_prompt;

/** The live screen a desktop, browser or phone tool acts on, and what stands in its way there. */
export interface PeripheralScreen {
  mid: string;
  name: string;
  href: string;
  locked: boolean;
  missingPerms: string[];
}

// Tools that drive a desktop, a browser or a phone: told by their own name, or by their server's.
const PERIPHERAL_TOOL = /^(computer|browser|mobile)_|_mobile_|playwright|devtools/;
const PERIPHERAL_SERVER = /playwright|devtools|chrome|mobile/;

/** Resolves the live screen link for a computer, browser or mobile tool approval when its target computer can share its
 *  screen; null for ordinary tools, launcher approvals, ambiguous names or computers without live screen sharing. */
export function peripheralScreenTarget(ix: Interaction, machines: Machine[]): PeripheralScreen | null {
  if (isLauncherApproval(ix)) return null;
  const { name, args } = personaToolAddress({
    id: ix.id, seq: 0, role: "assistant", kind: "tool_use", tool_name: ix.tool_name, tool_input: ix.tool_input,
  });
  const parsed = parseCallArgs(args) ?? {};
  const raw = (name || ix.tool_name || "").trim().toLowerCase();
  const [, scopedServer = "", tool = ""] = /^(?:mcp__(.+?)__)?(.*)$/.exec(raw) ?? [];
  const server = scopedServer || (ix.mcp_server_name?.trim().toLowerCase() ?? "");
  if (!PERIPHERAL_TOOL.test(tool) && !PERIPHERAL_SERVER.test(server)) return null;
  // computer_run and browser_run take a computer's id or its name; local MCP tools default to the session's computer.
  const key = toolString(parsed.machine) || toolString(parsed.machine_id) || ix.machine_id;
  if (!key) return null;
  const lower = key.toLowerCase();
  const named = machines.filter((m) => m.name.toLowerCase() === lower);
  const machine = machines.find((m) => m.id === key) ?? (named.length === 1 ? named[0] : undefined);
  if (!machine || !showsScreen(machine)) return null;
  return {
    mid: machine.id,
    name: machineWithHub(machine.id, machines),
    href: screenPath(machine.id),
    locked: machine.computer?.desktop === "locked",
    // Only computer control needs the macOS permissions: a browser or a phone runs without them.
    missingPerms: tool.startsWith("computer_") && machine.computer?.enabled ? missingPermissions(machine.computer) : [],
  };
}

export function PermissionCard({ ix }: { ix: Interaction }) {
  const [busy, setBusy] = useState(false);
  const [overlayOpen, setOverlayOpen] = useState(false);
  const redirecting = useRef(false);
  const launcher = isLauncherApproval(ix);
  const scope = launcher ? "" : alwaysScope(ix);
  // The key, a header's or variable's value, a computer's key: each in its own protected input.
  const secretFields = launcher ? (ix.fields ?? []).filter((f) => f.secret) : [];
  // Credentials stay in their inputs until an explicit approval.
  const inputs = useRef<Record<string, HTMLInputElement | null>>({});
  const [filled, setFilled] = useState<Record<string, boolean>>({});
  // A reference is typed in plain text, once the owner says it is one; never guessed from what was typed (DESIGN_SYSTEM.md 1.2 rule 4).
  const [references, setReferences] = useState<Record<string, boolean>>({});
  const fieldId = useId();
  // A shared chat's card identifies its local assistant and computer. It has no terminal to hand the request back to.
  const room = usePermissionRoom(ix.machine_id, ix.session_id, ix.id);
  const handBack = useStore(() => {
    const session = getSession(ix.machine_id, ix.session_id);
    return !session || sessionCan(session, "terminal");
  });
  const canSend = useStore(() => {
    const session = getSession(ix.machine_id, ix.session_id);
    return !session || sessionCan(session, "send");
  });
  const go = async (body: Record<string, unknown>) => {
    if (secretFields.length) {
      if (body.allow) {
        const values: Record<string, string> = {};
        for (const f of secretFields) {
          const value = inputs.current[f.key]?.value ?? "";
          if (!value.trim()) return;
          values[f.key] = value;
        }
        body = { ...body, values };
      }
      for (const f of secretFields) {
        const input = inputs.current[f.key];
        if (input) input.value = "";
      }
      setFilled({});
    }
    setBusy(true);
    await resolve(ix, body);
    setBusy(false);
  };
  /** Explicitly denies the pending coordinates and sends the marked screenshot back to the same session via outbox. */
  const denyAndRedirect = async (img: DraftImage, actionLabel: string, onDenied: () => void) => {
    if (busy || redirecting.current) return;
    redirecting.current = true;
    setBusy(true);
    try {
      const ok = await resolve(ix, {
        allow: false,
        message: t("chat-interactions.target_denied_message"),
      });
      if (!ok) return;
      onDenied();
      const sent = await sendToSession(ix.machine_id, ix.session_id, {
        text: t("chat-interactions.target_redirect_prompt", { action: actionLabel }),
        images: [{ mime: img.mime, data: img.data }],
      });
      if (sent) toast(t("chat-interactions.target_redirect_sent"), "ok");
    } finally {
      redirecting.current = false;
      setBusy(false);
    }
  };
  // Switching the kind of value starts the field over: what was typed as one is not sent as the other.
  const setReference = (key: string, on: boolean) => {
    const input = inputs.current[key];
    if (input) input.value = "";
    setFilled((was) => ({ ...was, [key]: false }));
    setReferences((was) => ({ ...was, [key]: on }));
  };
  // Enter allows (the Allow button), but never a launcher's change or what only the owner answers. Deny is never a key away.
  const byButton = launcher || ownerOnly(ix);
  const keys = useCardKeys({
    enter: () => {
      if (busy || byButton || overlayOpen) return false;
      void go(allowBody());
    },
  });
  const tapGuard = useChatCardTapGuard(ix);
  return (
    <InteractionCardFrame
      kicker={t("chat-interactions.permission_kicker")}
      waits
      title={launcher && ix.tool_title ? t("chat-interactions.confirm_title", { tool: ix.tool_title }) : t("chat-interactions.permission_title", { tool: cardToolName(ix) })}
      cardKeys={keys}
      tapGuard={tapGuard}
      note={scope}
      onDismiss={handBack && !room && !launcher && !isGate(ix) ? () => go({ dismiss: true }) : undefined}
      busy={busy}
      footer={
        <>
          <span className="flex min-w-0 gap-1.5">
            <Button size="sm" tone="quiet" disabled={busy} onClick={() => go(denyBody())}>
              {t("chat-interactions.deny")}
            </Button>
          </span>
          <span className="flex gap-1.5">
            {scope && (
              <Button size="sm" tone="secondary" disabled={busy} onClick={() => go({ allow: true, always: true })}>
                {t("chat-interactions.always_allow")}
              </Button>
            )}
            <Button size="sm" tone="primary" busy={busy} disabled={!secretFields.every((f) => filled[f.key])} onClick={() => go(allowBody())}>
              {t("chat-interactions.allow")}
              {!byButton && keys.focused && <Kbd>Enter</Kbd>}
            </Button>
          </span>
        </>
      }
    >
      <PermissionBody ix={ix} room={room} busy={busy} canSend={canSend} onOverlayOpen={setOverlayOpen} onDenyAndRedirect={denyAndRedirect}>
        {secretFields.length > 0 && (
          <div className="mt-1 flex flex-col gap-2 pb-ring">
            {secretFields.map((f, i) => {
              const id = `${fieldId}-${i}`;
              const referable = takesReference(f.key);
              const byReference = !!references[f.key];
              return (
                <div key={f.key} className="flex flex-col gap-1">
                  {/* With a finger the switch takes 44 px: a 36 px row and the 4 px under it keep that off the input. */}
                  <div className={cx("flex items-center justify-between gap-3", referable && "pointer-coarse:min-h-9")}>
                    <label id={`${id}-label`} htmlFor={id} className="min-w-0 text-label font-medium text-ink-2 [overflow-wrap:anywhere]">{f.label}</label>
                    {referable && (
                      <span className="flex shrink-0 items-center gap-2 text-label whitespace-nowrap text-ink-3">
                        <span aria-hidden>{t("settings-providerfields.use_reference")}</span>
                        <Switch label={t("settings-providerfields.use_reference")} describedBy={`${id}-label`} on={byReference} onChange={(on) => setReference(f.key, on)} />
                      </span>
                    )}
                  </div>
                  <input
                    // a new element for each kind: no undo brings a masked value back as plain text
                    key={byReference ? "reference" : "secret"}
                    id={id}
                    ref={(input) => {
                      inputs.current[f.key] = input;
                    }}
                    {...(byReference
                      ? { type: "text", placeholder: "op://...", autoComplete: "off", spellCheck: false }
                      : { type: "password", autoComplete: "one-time-code", ...SECRET_INPUT })}
                    autoCapitalize="off"
                    autoCorrect="off"
                    required
                    onInput={(e) => {
                      const on = !!e.currentTarget.value.trim();
                      setFilled((was) => ({ ...was, [f.key]: on }));
                    }}
                    className={cx("focus-ring h-9 w-full min-w-0 rounded-control bg-surface px-3 text-meta text-ink shadow-inset-field outline-none transition-shadow duration-(--dur-touch) placeholder:text-ink-3 focus:shadow-[inset_0_0_0_1px_var(--accent)] focus-visible:shadow-inset-field", byReference && "font-mono")}
                  />
                </div>
              );
            })}
            {/* Only for a source: a model provider's key is set in the environment of the Agents that run on it. */}
            {secretFields.some((f) => isSourceField(f.key)) && <p className="text-label leading-relaxed text-ink-3">{t("chat-interactions.source_secret_note")}</p>}
          </div>
        )}
      </PermissionBody>
    </InteractionCardFrame>
  );
}

function describeCoordinateAction(action: CoordinateAction): string {
  if (action.kind === "swipe" && action.end) {
    return t("chat-interactions.target_swipe", {
      x1: formatCoord(action.point.x),
      y1: formatCoord(action.point.y),
      x2: formatCoord(action.end.x),
      y2: formatCoord(action.end.y),
    });
  }
  const vars = { x: formatCoord(action.point.x), y: formatCoord(action.point.y) };
  if (action.kind === "double_tap") return t("chat-interactions.target_double_tap", vars);
  if (action.kind === "long_press") return t("chat-interactions.target_long_press", vars);
  return t("chat-interactions.target_tap", vars);
}

function TargetOverlay({ target }: { target: VerifiedTarget }) {
  const { thumb, at, to, action } = target;
  const swipe = action.kind === "swipe" && to ? swipeGeometry(at, to) : null;
  return (
    <svg
      data-permission-target-svg
      data-target-kind={action.kind}
      viewBox={`0 0 ${thumb.width} ${thumb.height}`}
      width={thumb.width}
      height={thumb.height}
      aria-hidden="true"
      className="pointer-events-none absolute inset-0 size-full"
    >
      {swipe ? (
        <>
          <line x1={at.x} y1={at.y} x2={swipe.shaftEnd.x} y2={swipe.shaftEnd.y} stroke="rgb(0 0 0 / 0.5)" strokeWidth={3.5} strokeLinecap="round" />
          <path d={swipe.headPath} fill="none" stroke="rgb(0 0 0 / 0.5)" strokeWidth={3.5} strokeLinecap="round" strokeLinejoin="round" />
          <circle cx={at.x} cy={at.y} r={4.5} fill="rgb(0 0 0 / 0.45)" />
          <line data-target-swipe-line x1={at.x} y1={at.y} x2={swipe.shaftEnd.x} y2={swipe.shaftEnd.y} stroke="var(--accent)" strokeWidth={2} strokeLinecap="round" />
          <path data-target-swipe-arrow d={swipe.headPath} fill="none" stroke="var(--accent)" strokeWidth={2} strokeLinecap="round" strokeLinejoin="round" />
          <circle data-target-swipe-start cx={at.x} cy={at.y} r={3.5} fill="var(--accent)" stroke="var(--surface)" strokeWidth={1.25} />
        </>
      ) : (
        <>
          <circle cx={at.x} cy={at.y} r={9.5} fill="color-mix(in srgb, var(--accent) 16%, transparent)" stroke="rgb(0 0 0 / 0.45)" strokeWidth={3.25} />
          <path d={`M${at.x - 13} ${at.y}h3.5M${at.x + 9.5} ${at.y}h3.5M${at.x} ${at.y - 13}v3.5M${at.x} ${at.y + 9.5}v3.5`} stroke="rgb(0 0 0 / 0.45)" strokeWidth={2.75} strokeLinecap="round" />
          <circle data-target-crosshair-ring cx={at.x} cy={at.y} r={9.5} fill="none" stroke="var(--accent)" strokeWidth={1.85} />
          <path data-target-crosshair-ticks d={`M${at.x - 13} ${at.y}h3.5M${at.x + 9.5} ${at.y}h3.5M${at.x} ${at.y - 13}v3.5M${at.x} ${at.y + 9.5}v3.5`} stroke="var(--accent)" strokeWidth={1.5} strokeLinecap="round" />
          <circle data-target-crosshair-dot cx={at.x} cy={at.y} r={2} fill="var(--accent)" stroke="var(--surface)" strokeWidth={0.9} />
        </>
      )}
    </svg>
  );
}

/** What the tool will do, field by field (Android PermissionRequestSummary): the agent's sentence, then the command,
 *  file or address under a small label, an edit's changes; a tool it does not know shows the hub's summary. `children`
 *  is what the card asks to be typed. The raw input stays one click away under it, open from the start when no field says
 *  what the tool does and nothing else does, or a gate gives only its reason: the owner judges that call by its input. */
function PermissionBody({
  ix,
  room,
  busy,
  canSend,
  onOverlayOpen,
  onDenyAndRedirect,
  children,
}: {
  ix: Interaction;
  room?: RoomRow;
  busy: boolean;
  canSend: boolean;
  onOverlayOpen: (open: boolean) => void;
  onDenyAndRedirect: (img: DraftImage, actionLabel: string, onDenied: () => void) => Promise<void>;
  children?: ReactNode;
}) {
  const launcher = isLauncherApproval(ix);
  const input = ix.tool_input ?? {};
  const hasInput = Object.keys(input).length > 0;
  const detail = permissionDetail(ix.tool_name, input);
  const compares = Boolean(detail) && DIFF_TOOLS.has(ix.tool_name ?? "");
  // the hub sends an approval's input whole, however large
  const diffs = useMemo(() => compares ? editDiffs({ id: ix.id, seq: 0, role: "assistant", kind: "tool_use", tool_name: ix.tool_name, tool_input: ix.tool_input ?? {} }) : null, [compares, ix.id, ix.tool_name, ix.tool_input]);
  const reason = permissionReason(ix.agent, ix.reason);
  const extra = detail ? summaryExtra(ix.summary, detail.fields) : "";
  const extraShown = extra && extra !== detail?.note && extra !== reason && !detail?.fields.some((f) => f.value === extra);
  const lead = detail ? undefined : ix.summary?.trim();
  // A gate's summary opens with why it asks, a sentence to read. What it lays out under that is the change itself, as a
  // settings write does: said there, its input stays a click away.
  const gate = isGate(ix);
  const [why, ...change] = gate && lead ? lead.split("\n\n") : [];

  const action = useMemo(() => extractCoordinateAction(ix), [ix]);
  const shared = useSharedTranscript(ix.machine_id, ix.session_id);
  const inspector = useInspectorChat(ix.machine_id, ix.session_id);
  const faults = usePictureFaults();
  const candidate = useMemo(() => {
    if (!action) return null;
    const items = shared?.items ?? inspector?.items ?? cachedConversationItems(ix.machine_id, ix.session_id);
    const found = latestTurnScreenshot(items, ix.machine_id, ix.session_id, action.surface);
    if (!found || faults.has(found.src)) return null;
    if (found.width && found.height && !validateCoordinates(action, { width: found.width, height: found.height })) return null;
    return found;
  }, [action, shared?.items, inspector?.items, ix.machine_id, ix.session_id, faults]);

  const imgRef = useRef<HTMLImageElement>(null);
  const [measured, setMeasured] = useState<{ src: string; width: number; height: number } | null>(null);
  const [failedSrc, setFailedSrc] = useState<string | null>(null);
  const activeSrc = candidate?.src ?? null;
  const natural = measured && measured.src === activeSrc ? measured : null;
  const errored = failedSrc !== null && failedSrc === activeSrc;

  useLayoutEffect(() => {
    const el = imgRef.current;
    if (!activeSrc || !el?.complete || !el.naturalWidth || !el.naturalHeight) return;
    setMeasured((prev) =>
      prev?.src === activeSrc && prev.width === el.naturalWidth && prev.height === el.naturalHeight
        ? prev
        : { src: activeSrc, width: el.naturalWidth, height: el.naturalHeight },
    );
  }, [activeSrc]);

  const verified = useMemo(() => {
    if (!action || !candidate || errored) return null;
    const dims = natural ?? (candidate.width && candidate.height ? { width: candidate.width, height: candidate.height } : null);
    return dims ? validateCoordinates(action, dims) : null;
  }, [action, candidate, errored, natural]);

  const needsProbe = Boolean(action && candidate && !errored && !natural && !(candidate.width && candidate.height));
  const actionLabel = verified ? describeCoordinateAction(verified.action) : "";

  const [overlay, setOverlay] = useState<{ mode: "viewer" | "editor"; fromViewer: boolean } | null>(null);
  const activeOverlay = verified && candidate ? overlay : null;
  useEffect(() => {
    onOverlayOpen(activeOverlay !== null);
    return () => onOverlayOpen(false);
  }, [activeOverlay, onOverlayOpen]);

  const [inputOverride, setInputOverride] = useState<boolean | null>(null);
  const defaultShowInput = !detail && !verified && (!lead || gate && !change.length);
  const showInput = inputOverride ?? defaultShowInput;
  const rawJsonLead = Boolean(verified && !gate && lead && lead.startsWith("{") && lead.endsWith("}") && parseCallArgs(lead));
  const shownLead = rawJsonLead ? undefined : lead;
  const machines = useStore((s) => s.machines);
  const assistant = room?.people[0].assistant.trim();
  const screen = useMemo(() => peripheralScreenTarget(ix, machines), [ix, machines]);
  const screenFact = screen
    ? screen.locked ? t("chat-sessionoverview.screen_locked", { name: screen.name })
      : screen.missingPerms.length > 0 ? t("chat-sessionoverview.screen_permissions", {
          name: screen.name,
          permissions: formatList(screen.missingPerms, { type: "conjunction", style: "narrow" }),
        })
        : ""
    : "";
  const canToggleInput = hasInput && Boolean(detail || lead || verified);
  // a subagent's call (Claude Code sends its parent's session with agent_id and agent_type): say which one asks
  // (#4376); the main session's own cards (agent_type alone, as `claude --agent x` sets it, or "main") say nothing
  const from = permissionFrom(ix);

  const handleImageLoad = (e: React.SyntheticEvent<HTMLImageElement>) => {
    if (!activeSrc) return;
    const { naturalWidth, naturalHeight } = e.currentTarget;
    if (naturalWidth > 0 && naturalHeight > 0) {
      setMeasured({ src: activeSrc, width: naturalWidth, height: naturalHeight });
    } else {
      setFailedSrc(activeSrc);
    }
  };
  const handleImageError = () => {
    if (activeSrc) setFailedSrc(activeSrc);
  };

  const viewerImages = useMemo<ViewerImage[]>(
    () => (verified && candidate ? [{ id: candidate.key, src: candidate.src, label: actionLabel }] : []),
    [verified, candidate, actionLabel],
  );
  const viewerActions = (): ViewerAction[] =>
    canSend
      ? [{ key: "retarget", icon: "pencil", label: t("chat-interactions.target_retarget"), run: () => setOverlay({ mode: "editor", fromViewer: true }) }]
      : [];

  return (
    <div className="flex flex-col gap-2">
      {room && <p data-permission-where className="text-label leading-snug text-ink-3 [overflow-wrap:anywhere]">
        {t("rooms-tasks.runs_on", {
          assistant: assistant ? t("rooms-tasks.permission_actor", { name: assistant }) : t("names.your_assistant"),
          computer: machineWithHub(ix.machine_id, machines),
          room: roomName(room),
        })}
      </p>}
      {from && <p data-permission-from title={from} className="whitespace-pre-wrap break-words text-[12px] leading-snug text-ink-3 [overflow-wrap:anywhere]">{from}</p>}
      {needsProbe && candidate && (
        <img ref={imgRef} src={candidate.src} alt="" className="hidden" onLoad={handleImageLoad} onError={handleImageError} />
      )}
      {verified && candidate && (
        <div data-permission-target className="flex items-start gap-3">
          <button
            type="button"
            data-permission-target-preview
            onClick={() => setOverlay({ mode: "viewer", fromViewer: false })}
            aria-label={t("chat-interactions.target_preview_label", { action: actionLabel })}
            title={actionLabel}
            className="touch-hit group shrink-0 rounded-[8px] focus-ring"
            style={{ width: verified.thumb.width, height: verified.thumb.height }}
          >
            <span className="relative block size-full overflow-hidden rounded-[8px] bg-inset shadow-hairline">
              <img
                ref={imgRef}
                src={candidate.src}
                alt=""
                draggable={false}
                onLoad={handleImageLoad}
                onError={handleImageError}
                className="block size-full select-none"
              />
              <TargetOverlay target={verified} />
            </span>
          </button>
          <div className="flex min-w-0 flex-1 flex-col gap-1 py-0.5">
            <p data-permission-target-summary className="text-meta font-medium leading-snug text-ink [overflow-wrap:anywhere]">
              {actionLabel}
            </p>
            {verified.action.text && (
              <p
                data-permission-target-text
                title={verified.action.text}
                className="truncate rounded-chip bg-inset px-2 py-0.5 font-mono text-label text-ink-2 shadow-hairline"
              >
                {verified.action.text}
              </p>
            )}
            <p className="text-label leading-snug text-ink-3 [overflow-wrap:anywhere]">
              {t(canSend ? "chat-interactions.target_zoom_hint" : "chat-interactions.target_zoom_only_hint")}
            </p>
            {canSend && (
              <button
                type="button"
                data-permission-target-retarget
                disabled={busy}
                onClick={() => setOverlay({ mode: "editor", fromViewer: false })}
                className="touch-hit inline-flex w-fit items-center gap-1 rounded-chip text-label font-medium whitespace-nowrap text-accent-ink hover:underline disabled:opacity-40"
              >
                <Icon name="pencil" size={12} className="shrink-0" />
                {t("chat-interactions.target_retarget")}
              </button>
            )}
          </div>
        </div>
      )}
      {reason && <p className="text-[13px] leading-relaxed whitespace-pre-wrap break-words text-ink-2 [overflow-wrap:anywhere]">{reason}</p>}
      {detail?.note && <p className="text-[13px] leading-relaxed whitespace-pre-wrap break-words text-ink [overflow-wrap:anywhere]">{detail.note}</p>}
      {detail?.fields.map((f) => (
        <div key={f.label}>
          <div className="mb-1 text-[11px] font-medium text-ink-3">{t(`chat-interactions.field_${f.label}`)}</div>
          <pre className={CODE_BOX}>{f.value}</pre>
        </div>
      ))}
      {diffs && diffs.length > 0 && (
        <div>
          <div className="mb-1 text-[11px] font-medium text-ink-3">{t(ix.tool_name === "Write" ? "chat-interactions.field_content" : "chat-interactions.field_changes")}</div>
          <div className="flex max-h-48 [.ck-card_&]:max-h-none flex-col gap-2 overflow-auto">
            <DiffBlocks diffs={diffs} />
          </div>
        </div>
      )}
      {extraShown && <p className="text-[12.5px] leading-relaxed whitespace-pre-wrap break-words text-ink-2 [overflow-wrap:anywhere]">{extra}</p>}
      {/* The manager's own approval: a block per thing changed, its first line naming it. */}
      {shownLead && launcher && shownLead.split("\n\n").map((block, i) => {
        const [name, ...facts] = block.split("\n");
        return (
          <div key={i} className="whitespace-pre-wrap [overflow-wrap:anywhere]">
            <p className="text-meta font-medium text-ink">{name}</p>
            {facts.length > 0 && <p className="text-label leading-relaxed text-ink-2">{facts.join("\n")}</p>}
          </div>
        );
      })}
      {shownLead && !launcher && (ix.format === "markdown" ? <Markdown text={shownLead} small compact />
        : !gate ? <pre className={CODE_BOX}>{shownLead}</pre> : <>
          <p className="text-meta leading-relaxed whitespace-pre-wrap break-words text-ink-2 [overflow-wrap:anywhere]">{why}</p>
          {change.length > 0 && <pre className={CODE_BOX}>{change.join("\n\n")}</pre>}
        </>)}
      {children}
      {screenFact && (
        <p data-permission-screen-fact className="text-label leading-snug text-attention [overflow-wrap:anywhere]">
          {screenFact}
        </p>
      )}
      {(canToggleInput || screen) && (
        <div className="flex flex-wrap items-center gap-x-3 gap-y-1 pointer-coarse:gap-y-3">
          {canToggleInput && (
            <button type="button" aria-expanded={showInput} onClick={() => setInputOverride((v) => !(v ?? defaultShowInput))} className="touch-hit flex items-center gap-1 text-label whitespace-nowrap text-ink-3 transition-colors hover:text-ink">
              <Chevron open={showInput} size={11} />
              {t(showInput ? "chat-interactions.hide_input" : "chat-interactions.show_input")}
            </button>
          )}
          {screen && (
            <a
              href={screen.href}
              target="_blank"
              rel="noopener noreferrer"
              data-permission-view-screen
              title={t("machines-machinedetail.screen_hint")}
              className="touch-hit inline-flex items-center gap-1 rounded-chip text-label whitespace-nowrap text-accent-ink hover:underline"
            >
              <Icon name="monitor" size={12} className="shrink-0" />
              {t("machines-machinedetail.screen")}
            </a>
          )}
        </div>
      )}
      {showInput && <pre className={cx(CODE_BOX, gate && "[overflow-wrap:anywhere]")}>{JSON.stringify(input, null, 2)}</pre>}
      {activeOverlay?.mode === "viewer" && verified && candidate && (
        <ImageViewer
          images={viewerImages}
          start={0}
          onClose={() => setOverlay(null)}
          actions={viewerActions}
        />
      )}
      {activeOverlay?.mode === "editor" && verified && candidate && canSend && (
        <TargetImageEditor
          src={candidate.src}
          doneTitle={t("chat-interactions.target_deny_redirect")}
          onClose={() => setOverlay(null)}
          onCancel={() => setOverlay(activeOverlay.fromViewer ? { mode: "viewer", fromViewer: false } : null)}
          onDone={(img) => {
            void onDenyAndRedirect(img, actionLabel, () => setOverlay(null));
          }}
        />
      )}
    </div>
  );
}
