// Tool approval is not part of the chat's first screen: load the complete card with the first permission interaction,
// as CommandScreenCard does.
import { useId, useMemo, useRef, useState, type ReactNode } from "react";
import { formatList, t } from "../../i18n";
import { alwaysScope, offersAlways } from "../../lib/always-scope";
import { missingPermissions, screenPath, showsScreen } from "../../lib/computer";
import { machineWithHub } from "../../lib/mesh";
import { parseCallArgs, personaToolAddress, toolString } from "../../lib/persona-tool-address";
import { allowBody, denyBody } from "../../lib/quick-answers";
import { cardToolName } from "../../lib/turn-labels";
import type { Interaction, Machine } from "../../lib/types";
import { Button, cx, Kbd, SECRET_INPUT, Switch } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { Chevron } from "../../ui/icons/IconTurn";
import { Markdown } from "../../ui/Markdown";
import { isLauncherApproval, permissionDetail, permissionReason, summaryExtra } from "../../lib/tool-detail";
import { DIFF_TOOLS, DiffBlocks, editDiffs } from "./ActionRow";
import { useChatCardTapGuard } from "./card-tap-guard";
import { sessionCan } from "../../lib/format";
import { getSession, useStore } from "../../lib/store";
import { InteractionCardFrame } from "./InteractionCardFrame";
import { resolve } from "./interaction-actions";
import { permissionFrom } from "./interaction-attribution";
import { useCardKeys } from "./use-card-keys";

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
  const launcher = isLauncherApproval(ix);
  // The key, a header's or variable's value, a computer's key: each in its own protected input.
  const secretFields = launcher ? (ix.fields ?? []).filter((f) => f.secret) : [];
  // Credentials stay in their inputs until an explicit approval.
  const inputs = useRef<Record<string, HTMLInputElement | null>>({});
  const [filled, setFilled] = useState<Record<string, boolean>>({});
  // A reference is typed in plain text, once the owner says it is one; never guessed from what was typed (DESIGN_SYSTEM.md 1.2 rule 4).
  const [references, setReferences] = useState<Record<string, boolean>>({});
  const fieldId = useId();
  const handBack = useStore(() => {
    const session = getSession(ix.machine_id, ix.session_id);
    return !session || sessionCan(session, "terminal");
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
      if (busy || byButton) return false;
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
      note={launcher ? "" : alwaysScope(ix)}
      onDismiss={handBack && !launcher && !isGate(ix) ? () => go({ dismiss: true }) : undefined}
      busy={busy}
      footer={
        <>
          <span className="flex min-w-0 gap-1.5">
            <Button size="sm" tone="quiet" disabled={busy} onClick={() => go(denyBody())}>
              {t("chat-interactions.deny")}
            </Button>
          </span>
          <span className="flex gap-1.5">
            {/* Only where an Always is kept (offersAlways): never on the manager's own cards. */}
            {!launcher && offersAlways(ix) && (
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
      <PermissionBody ix={ix}>
        {secretFields.length > 0 && (
          <div className="mt-1 flex flex-col gap-2">
            {secretFields.map((f, i) => {
              const id = `${fieldId}-${i}`;
              const referable = takesReference(f.key);
              const byReference = !!references[f.key];
              return (
                <div key={f.key} className="flex flex-col gap-1">
                  {/* With a finger the switch takes 44 px: a 36 px row and the 4 px under it keep that off the input. */}
                  <div className={cx("flex items-center justify-between gap-3", referable && "pointer-coarse:min-h-9")}>
                    <label id={`${id}-label`} htmlFor={id} className="min-w-0 text-label text-ink-2 [overflow-wrap:anywhere]">{f.label}</label>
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
                    className={cx("focus-ring h-11 min-w-0 rounded-control bg-surface px-3 text-base text-ink shadow-btn placeholder:text-ink-3", byReference && "font-mono")}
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

/** What the tool will do, field by field (Android PermissionRequestSummary): the agent's sentence, then the command,
 *  file or address under a small label, an edit's changes; a tool it does not know shows the hub's summary. `children`
 *  is what the card asks to be typed. The raw input stays one click away under it, open from the start when no field says
 *  what the tool does and nothing else does, or a gate gives only its reason: the owner judges that call by its input. */
function PermissionBody({ ix, children }: { ix: Interaction; children?: ReactNode }) {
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
  const [showInput, setShowInput] = useState(!detail && (!lead || gate && !change.length));
  const machines = useStore((s) => s.machines);
  const screen = useMemo(() => peripheralScreenTarget(ix, machines), [ix, machines]);
  const screenFact = screen
    ? screen.locked ? t("chat-sessionoverview.screen_locked", { name: screen.name })
      : screen.missingPerms.length > 0 ? t("chat-sessionoverview.screen_permissions", {
          name: screen.name,
          permissions: formatList(screen.missingPerms, { type: "conjunction", style: "narrow" }),
        })
        : ""
    : "";
  const canToggleInput = hasInput && Boolean(detail || lead);
  // a subagent's call (Claude Code sends its parent's session with agent_id and agent_type): say which one asks
  // (#4376); the main session's own cards (agent_type alone, as `claude --agent x` sets it, or "main") say nothing
  const from = permissionFrom(ix);
  return (
    <div className="flex flex-col gap-2">
      {from && <p data-permission-from title={from} className="whitespace-pre-wrap break-words text-[12px] leading-snug text-ink-3 [overflow-wrap:anywhere]">{from}</p>}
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
      {lead && launcher && lead.split("\n\n").map((block, i) => {
        const [name, ...facts] = block.split("\n");
        return (
          <div key={i} className="whitespace-pre-wrap [overflow-wrap:anywhere]">
            <p className="text-meta font-medium text-ink">{name}</p>
            {facts.length > 0 && <p className="text-label leading-relaxed text-ink-2">{facts.join("\n")}</p>}
          </div>
        );
      })}
      {lead && !launcher && (ix.format === "markdown" ? <Markdown text={lead} small compact />
        : !gate ? <pre className={CODE_BOX}>{lead}</pre> : <>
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
            <button type="button" aria-expanded={showInput} onClick={() => setShowInput((v) => !v)} className="touch-hit flex items-center gap-1 text-label whitespace-nowrap text-ink-3 transition-colors hover:text-ink">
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
    </div>
  );
}
