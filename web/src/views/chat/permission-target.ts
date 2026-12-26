import { imageURL } from "../../lib/api";
import { feedCacheScope, readFeedCache, readMemoryPage } from "../../lib/feed-cache";
import { isRecord, parseCallArgs, personaToolAddress, toolString } from "../../lib/persona-tool-address";
import { isConnectionApproval, isLauncherApproval, isSecretHandoff } from "../../lib/tool-detail";
import { sourceOf, turnImages } from "../../lib/turn-images";
import { segments } from "../../lib/turn-segments";
import type { Interaction, Item } from "../../lib/types";

export type CoordinateSurface = "mobile" | "browser" | "desktop" | "unknown";
export type CoordinateKind = "tap" | "double_tap" | "long_press" | "swipe";

export interface CoordinatePoint {
  x: number;
  y: number;
}

export interface CoordinateAction {
  kind: CoordinateKind;
  surface: CoordinateSurface;
  /** Target point (tap / double_tap / long_press) or start point (swipe). */
  point: CoordinatePoint;
  /** End point for swipe / drag; absent for single-point actions. */
  end?: CoordinatePoint;
  /** Explicit reference coordinate-space dimensions declared in tool_input. */
  reference?: { width: number; height: number };
  /** Exact text carried alongside a coordinate input action (type_keys / fill_text / type_text). */
  text?: string;
}

export interface ScreenshotCandidate {
  key: string;
  src: string;
  label: string;
  width?: number;
  height?: number;
}

export interface VerifiedTarget {
  action: CoordinateAction;
  image: { width: number; height: number };
  space: { width: number; height: number };
  thumb: { width: number; height: number };
  at: CoordinatePoint;
  to?: CoordinatePoint;
}

export const MAX_TARGET_THUMB_HEIGHT = 120;
export const MAX_TARGET_THUMB_WIDTH = 168;
const MAX_ASPECT_DRIFT = 0.05;

const COORD_TOOL = /^(computer|browser|mobile|cua)_|_(mobile|cua)_|playwright|devtools/;
const COORD_SERVER = /playwright|devtools|chrome|mobile|cua/;
const PIXEL_SPACE = /^(px|pixel|pixels|image|screen|screen_px|device_px)$/i;
const TEXT_INPUT_HINT = /type|fill|input|write|text/i;
const DOUBLE_TAP_HINT = /double[_-]?(tap|click)/i;
const LONG_PRESS_HINT = /long[_-]?press|hold/i;

const REFERENCE_DIM_PAIRS: readonly (readonly [string, string])[] = [
  ["reference_width", "reference_height"],
  ["screen_width", "screen_height"],
  ["image_width", "image_height"],
  ["viewport_width", "viewport_height"],
  ["display_width", "display_height"],
];

const SPACE_KEYS = ["coordinate_space", "coord_space", "coordinates_unit", "units", "unit"] as const;
const AMBIGUOUS_TARGET_KEYS = ["window_id", "window", "element_token", "offset_x", "offset_y"] as const;

const finiteNumber = (value: unknown): number | undefined =>
  typeof value === "number" && Number.isFinite(value) ? value : undefined;

const positiveNumber = (value: unknown): number | undefined => {
  const n = finiteNumber(value);
  return n !== undefined && n > 0 ? n : undefined;
};

/** Formats a numeric coordinate concisely without floating-point noise. */
export function formatCoord(value: number): string {
  return Number.isInteger(value) ? String(value) : String(Math.round(value * 10) / 10);
}

function classifySurface(tool: string, server: string): CoordinateSurface {
  if (/(?:^|_)mobile(?:_|$)/.test(tool) || /^(?:android|ios)_/.test(tool) || /(?:^|[^a-z])(?:mobile|android|ios)(?:$|[^a-z])/.test(server)) {
    return "mobile";
  }
  if (/browser|playwright|devtools/.test(tool) || /playwright|devtools|chrome/.test(server)) {
    return "browser";
  }
  if (/^computer_|(?:^|_)cua(?:_|$)/.test(tool) || /(?:^|[^a-z])cua(?:$|[^a-z])/.test(server)) {
    return "desktop";
  }
  return "unknown";
}

function hasAmbiguousSpace(obj: Record<string, unknown>): boolean {
  if (obj.normalized === true || obj.relative === true) return true;
  for (const key of AMBIGUOUS_TARGET_KEYS) {
    if (obj[key] !== undefined && obj[key] !== null && obj[key] !== "") return true;
  }
  if (isRecord(obj.target) && (obj.target.kind === "window" || obj.target.window_id !== undefined || obj.target.element_token !== undefined)) {
    return true;
  }
  for (const key of SPACE_KEYS) {
    const raw = obj[key];
    if (raw === undefined || raw === null || raw === "") continue;
    if (typeof raw !== "string" || !PIXEL_SPACE.test(raw.trim())) return true;
  }
  return false;
}

/** Reads explicit reference dimensions; returns `null` when an incomplete or invalid pair was declared. */
function readReferenceSize(sources: readonly Record<string, unknown>[]): { width: number; height: number } | undefined | null {
  for (const src of sources) {
    for (const [wk, hk] of REFERENCE_DIM_PAIRS) {
      const hasW = src[wk] !== undefined && src[wk] !== null;
      const hasH = src[hk] !== undefined && src[hk] !== null;
      if (!hasW && !hasH) continue;
      if (!hasW || !hasH) return null;
      const width = positiveNumber(src[wk]);
      const height = positiveNumber(src[hk]);
      if (!width || !height) return null;
      return { width, height };
    }
  }
  return undefined;
}

function looksNormalizedFraction(values: readonly number[]): boolean {
  return values.every((v) => v >= 0 && v <= 1) && values.some((v) => !Number.isInteger(v));
}

function hasAnyCoordinateKey(obj: Record<string, unknown>): boolean {
  return (
    obj.x !== undefined || obj.y !== undefined
    || obj.start_x !== undefined || obj.start_y !== undefined || obj.end_x !== undefined || obj.end_y !== undefined
    || obj.from_x !== undefined || obj.from_y !== undefined || obj.to_x !== undefined || obj.to_y !== undefined
  );
}

interface UnwrappedStep {
  name: string;
  args: Record<string, unknown>;
}

/** Unwraps one Cua Driver / computer_run step: `{ tool, args }`, `{ action, x, y }`, or `{ click: { x, y } }`. */
function unwrapStep(raw: unknown): UnwrappedStep | null {
  if (!isRecord(raw)) return null;
  const named = toolString(raw.tool) || toolString(raw.action);
  if (named) {
    const nested = parseCallArgs(raw.args);
    return { name: named.toLowerCase(), args: nested ? { ...raw, ...nested } : raw };
  }
  const keys = Object.keys(raw).filter((k) => k !== "wait_for" && k !== "expect" && k !== "timeout_ms");
  if (keys.length === 1) {
    const inner = raw[keys[0]];
    if (isRecord(inner)) return { name: keys[0].toLowerCase(), args: inner };
  }
  return null;
}

function extractTypedText(name: string, obj: Record<string, unknown>): string | undefined {
  if (!TEXT_INPUT_HINT.test(name)) return undefined;
  const text = toolString(obj.text) || toolString(obj.keys) || toolString(obj.value);
  return text || undefined;
}

/** Extracts an unambiguous pixel-space coordinate action from a peripheral permission card. Returns null for ordinary
 *  tools, multi-target batches, window-relative calls or ambiguous coordinate spaces so the card stays plain text. */
export function extractCoordinateAction(ix: Interaction): CoordinateAction | null {
  if (isLauncherApproval(ix) || isConnectionApproval(ix) || isSecretHandoff(ix)) return null;
  const { name, args } = personaToolAddress({
    id: ix.id, seq: 0, role: "assistant", kind: "tool_use", tool_name: ix.tool_name, tool_input: ix.tool_input,
  });
  const parsed = parseCallArgs(args);
  if (!parsed) return null;

  const raw = (name || ix.tool_name || "").trim().toLowerCase();
  const [, scopedServer = "", tool = ""] = /^(?:mcp__(.+?)__)?(.*)$/.exec(raw) ?? [];
  const server = scopedServer || (ix.mcp_server_name?.trim().toLowerCase() ?? "");
  if (!COORD_TOOL.test(tool) && !COORD_SERVER.test(server)) return null;

  const surface = classifySurface(tool, server);
  let targetObj: Record<string, unknown> = parsed;
  let actionName = tool;
  let companionText: string | undefined;

  if (Array.isArray(parsed.steps)) {
    if (toolString(parsed.script)) return null;
    const coordSteps: UnwrappedStep[] = [];
    for (const rawStep of parsed.steps) {
      const step = unwrapStep(rawStep);
      if (!step) continue;
      if (hasAnyCoordinateKey(step.args)) coordSteps.push(step);
      else if (!companionText) companionText = extractTypedText(step.name, step.args);
    }
    if (coordSteps.length !== 1) return null;
    targetObj = coordSteps[0].args;
    actionName = coordSteps[0].name || tool;
  } else if (!hasAnyCoordinateKey(parsed)) {
    return null;
  }

  if (hasAmbiguousSpace(parsed) || (targetObj !== parsed && hasAmbiguousSpace(targetObj))) return null;

  const reference = readReferenceSize(targetObj === parsed ? [parsed] : [targetObj, parsed]);
  if (reference === null) return null;

  const text = extractTypedText(actionName, targetObj) ?? extractTypedText(tool, parsed) ?? companionText;

  // Swipe / drag coordinates take precedence when present.
  const swipeKeys =
    targetObj.start_x !== undefined || targetObj.start_y !== undefined || targetObj.end_x !== undefined || targetObj.end_y !== undefined
      ? (["start_x", "start_y", "end_x", "end_y"] as const)
      : targetObj.from_x !== undefined || targetObj.from_y !== undefined || targetObj.to_x !== undefined || targetObj.to_y !== undefined
        ? (["from_x", "from_y", "to_x", "to_y"] as const)
        : null;

  if (swipeKeys) {
    const [sxKey, syKey, exKey, eyKey] = swipeKeys;
    const sx = finiteNumber(targetObj[sxKey]);
    const sy = finiteNumber(targetObj[syKey]);
    const ex = finiteNumber(targetObj[exKey]);
    const ey = finiteNumber(targetObj[eyKey]);
    if (sx === undefined || sy === undefined || ex === undefined || ey === undefined) return null;
    if (sx < 0 || sy < 0 || ex < 0 || ey < 0) return null;
    if (!reference && looksNormalizedFraction([sx, sy, ex, ey])) return null;
    if (sx === ex && sy === ey) {
      return { kind: "tap", surface, point: { x: sx, y: sy }, reference, text };
    }
    return { kind: "swipe", surface, point: { x: sx, y: sy }, end: { x: ex, y: ey }, reference, text };
  }

  const x = finiteNumber(targetObj.x);
  const y = finiteNumber(targetObj.y);
  if (x === undefined || y === undefined || x < 0 || y < 0) return null;
  if (!reference && looksNormalizedFraction([x, y])) return null;

  const kind: CoordinateKind = DOUBLE_TAP_HINT.test(actionName)
    ? "double_tap"
    : LONG_PRESS_HINT.test(actionName)
      ? "long_press"
      : "tap";

  return { kind, surface, point: { x, y }, reference, text };
}

/** Verifies that all coordinates lie inside the verified image's pixel space (or an aspect-matched reference space)
 *  and computes the exact proportional thumbnail and overlay pixel positions. Returns null on any mismatch. */
export function validateCoordinates(
  action: CoordinateAction,
  image: { width: number; height: number },
): VerifiedTarget | null {
  if (!positiveNumber(image.width) || !positiveNumber(image.height)) return null;

  let space = image;
  if (action.reference) {
    if (!positiveNumber(action.reference.width) || !positiveNumber(action.reference.height)) return null;
    const refRatio = action.reference.width / action.reference.height;
    const imgRatio = image.width / image.height;
    if (Math.abs(refRatio - imgRatio) / Math.max(refRatio, imgRatio) > MAX_ASPECT_DRIFT) return null;
    space = action.reference;
  }

  const inside = (p: CoordinatePoint) =>
    Number.isFinite(p.x) && Number.isFinite(p.y)
    && p.x >= 0 && p.x <= space.width
    && p.y >= 0 && p.y <= space.height;

  if (!inside(action.point)) return null;
  if (action.end && !inside(action.end)) return null;

  const scale = Math.min(MAX_TARGET_THUMB_HEIGHT / image.height, MAX_TARGET_THUMB_WIDTH / image.width);
  const thumb = {
    width: Math.max(1, Math.round(image.width * scale)),
    height: Math.max(1, Math.round(image.height * scale)),
  };
  const project = (p: CoordinatePoint): CoordinatePoint => ({
    x: (p.x / space.width) * thumb.width,
    y: (p.y / space.height) * thumb.height,
  });

  return {
    action,
    image: { width: image.width, height: image.height },
    space,
    thumb,
    at: project(action.point),
    to: action.end ? project(action.end) : undefined,
  };
}

/** Geometry for a crisp swipe shaft and directional chevron arrowhead in thumbnail CSS pixel coordinates. */
export function swipeGeometry(from: CoordinatePoint, to: CoordinatePoint): { shaftEnd: CoordinatePoint; headPath: string } | null {
  const dx = to.x - from.x;
  const dy = to.y - from.y;
  const dist = Math.hypot(dx, dy);
  if (dist < 4) return null;
  const ux = dx / dist;
  const uy = dy / dist;
  const headLen = Math.min(7, dist * 0.45);
  const wing = headLen * 0.62;
  const baseX = to.x - ux * headLen;
  const baseY = to.y - uy * headLen;
  const lx = baseX - uy * wing;
  const ly = baseY + ux * wing;
  const rx = baseX + uy * wing;
  const ry = baseY - ux * wing;
  return {
    shaftEnd: { x: to.x - ux * 1.2, y: to.y - uy * 1.2 },
    headPath: `M${lx.toFixed(2)} ${ly.toFixed(2)}L${to.x.toFixed(2)} ${to.y.toFixed(2)}L${rx.toFixed(2)} ${ry.toFixed(2)}`,
  };
}

function toolNameSurface(toolName: string): CoordinateSurface {
  const raw = toolName.trim().toLowerCase();
  const [, server = "", tool = ""] = /^(?:mcp__(.+?)__)?(.*)$/.exec(raw) ?? [];
  return classifySurface(tool, server);
}

/** Finds the latest real device/browser screenshot from the current turn's loaded TurnImages (0 extra network calls). */
export function latestTurnScreenshot(
  items: readonly Item[],
  mid: string,
  sid: string,
  surface: CoordinateSurface,
): ScreenshotCandidate | null {
  if (!items.length) return null;
  const seg = segments([...items]).at(-1);
  if (!seg) return null;

  const byCall = new Map<string, string>();
  const byItemKey = new Map<string, string>();
  for (const step of seg.steps) {
    if (step.kind === "tool") {
      const addr = personaToolAddress(step.use);
      const resolved = (addr.name || step.use.tool_name || "").trim().toLowerCase();
      if (step.use.tool_use_id) byCall.set(step.use.tool_use_id, resolved);
      byCall.set(step.use.id, resolved);
    } else if (step.kind === "fold") {
      for (const folded of step.item.fold?.images ?? []) {
        if (folded.item_id && folded.tool) byItemKey.set(`i:${folded.item_id}`, folded.tool.trim().toLowerCase());
      }
    }
  }

  const images = turnImages(seg);
  for (let i = images.length - 1; i >= 0; i--) {
    const img = images[i];
    if (!img.item) continue;
    const callTool = (img.item.tool_use_id && byCall.get(img.item.tool_use_id)) || byItemKey.get(img.key) || "";
    const resolvedSource = img.source === "screenshot" || img.source === "browser"
      ? img.source
      : callTool ? sourceOf(callTool) : img.source;
    if (resolvedSource !== "screenshot" && resolvedSource !== "browser") continue;

    const imgSurface: CoordinateSurface = callTool
      ? toolNameSurface(callTool)
      : resolvedSource === "browser"
        ? "browser"
        : "unknown";
    if (surface !== "unknown" && imgSurface !== "unknown" && surface !== imgSurface) continue;

    const src = img.item.image?.data
      ? `data:${img.item.image.mime};base64,${img.item.image.data}`
      : imageURL(mid, sid, img.item.id);
    return {
      key: img.key,
      src,
      label: img.label,
      width: positiveNumber(img.width ?? img.item.image?.width),
      height: positiveNumber(img.height ?? img.item.image?.height),
    };
  }
  return null;
}

/** Reads already-cached transcript items for a session without making any network request. */
export function cachedConversationItems(mid: string, sid: string): readonly Item[] {
  const scope = feedCacheScope();
  if (!scope) return [];
  const mem = readMemoryPage(scope, mid, sid);
  if (mem?.items.length) return mem.items;
  const feed = readFeedCache(scope);
  if (feed && feed.machineID === mid && feed.sessionID === sid && feed.items.length) return feed.items;
  return [];
}
