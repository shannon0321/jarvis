import streamSchema from "../../../schema/extension/stream.schema.json?raw";
import viewSchema from "../../../schema/extension/view.schema.json?raw";
import protocolSchema from "../../../schema/extension/protocol.schema.json?raw";
import { array } from "./extension-ui-fields";
import { isObject } from "./extension-ui-read";
import type { UIStreamCapability, UIStreamDelta, UIStreamEvent, UIStreamRequest, UIStreamServerEnvelope, UIStreamSnapshot } from "./extension-wire";

// Allow the manager's bounded confirmation and callback windows plus transport time.
export const STREAM_LIMITS = Object.freeze({ frame: 1024 * 1024, request: 64 * 1024, operations: 256, nodes: 300, depth: 16, pending: 64, delivery: 45_000 });
export const bytes = (s: string) => new TextEncoder().encode(s).length;
export const has = (v: object, key: string) => Object.prototype.hasOwnProperty.call(v, key);
export function fail(why: string): never { throw new Error(why); }
const length = (s: string) => Array.from(s).length;

// Validate the same schema subset as the generator, including reference overlays. It is data, not
// extension JavaScript. Discriminator dispatch avoids scanning all native variants for every item.
type Schema = Record<string, unknown>;
const defs = new Map<string, Schema>();
for (const source of [streamSchema, viewSchema, protocolSchema]) {
  const parsed: unknown = JSON.parse(source);
  if (!isObject(parsed) || !isObject(parsed.$defs)) fail("Missing stream schema definitions");
  for (const [name, definition] of Object.entries(parsed.$defs)) {
    if (!isObject(definition)) fail("Invalid stream schema definition");
    defs.set(name, definition);
  }
}
const ref = (s: Schema): Schema => defs.get(typeof s.$ref === "string" ? s.$ref.split("/$defs/")[1] : "") ?? fail("Unknown schema reference");
function validates(s: Schema, v: unknown): boolean {
  if (s.$ref && !validates(ref(s), v)) return false;
  if (has(s, "const") && v !== s.const) return false;
  if (array(s.enum) && !s.enum.includes(v)) return false;
  if (array(s.oneOf)) {
    if (!s.oneOf.every(isObject)) fail("Invalid stream schema alternatives");
    let branches = s.oneOf;
    if (typeof s["x-discriminator"] === "string" && isObject(v)) {
      const tag = s["x-discriminator"];
      branches = branches.filter((b) => {
        const target = b.$ref ? ref(b) : b;
        const property = isObject(target.properties) ? target.properties[tag] : undefined;
        return isObject(property) && property.const === v[tag];
      });
    }
    if (branches.filter((b) => validates(b, v)).length !== 1) return false;
  }
  if (s.type === "null" && v !== null) return false;
  if (s.type === "boolean" && typeof v !== "boolean") return false;
  if (s.type === "string") {
    if (typeof v !== "string") return false;
    const n = length(v);
    if (typeof s.minLength === "number" && n < s.minLength || typeof s.maxLength === "number" && n > s.maxLength) return false;
    if (typeof s.pattern === "string" && !new RegExp(s.pattern).test(v)) return false;
  }
  if (s.type === "number" || s.type === "integer") {
    if (typeof v !== "number" || !Number.isFinite(v) || s.type === "integer" && !Number.isSafeInteger(v)) return false;
    if (typeof s.minimum === "number" && v < s.minimum || typeof s.maximum === "number" && v > s.maximum) return false;
  }
  if (s.type === "array") {
    if (!array(v)) return false;
    if (typeof s.minItems === "number" && v.length < s.minItems || typeof s.maxItems === "number" && v.length > s.maxItems) return false;
    if (s.uniqueItems && new Set(v.map((x) => JSON.stringify(x))).size !== v.length) return false;
    const item = s.items;
    if (isObject(item) && !v.every((value) => validates(item, value))) return false;
  }
  // Overlays have properties without repeating type: object. Required-only oneOf branches too.
  if (s.type === "object" || s.properties || s.required) {
    if (!isObject(v)) return false;
    const names = Object.keys(v);
    if (typeof s.minProperties === "number" && names.length < s.minProperties || typeof s.maxProperties === "number" && names.length > s.maxProperties) return false;
    if (array(s.required) && !s.required.every((k) => typeof k === "string" && has(v, k))) return false;
    const props = isObject(s.properties) ? s.properties : {};
    for (const k of names) {
      if (isObject(s.propertyNames) && !validates(s.propertyNames, k)) return false;
      const property = has(props, k) ? props[k] : undefined;
      if (isObject(property)) { if (!validates(property, v[k])) return false; }
      else if (s.additionalProperties === false) return false;
      else if (isObject(s.additionalProperties) && !validates(s.additionalProperties, v[k])) return false;
    }
  }
  return true;
}
interface StreamSchemas {
  UIStreamServerEnvelope: UIStreamServerEnvelope;
  UIStreamSnapshot: UIStreamSnapshot;
  UIStreamDelta: UIStreamDelta;
  UIStreamCapability: UIStreamCapability;
  UIStreamRequest: UIStreamRequest;
  UIStreamEvent: UIStreamEvent;
}

export function schema<K extends keyof StreamSchemas>(name: K, value: unknown): asserts value is StreamSchemas[K] {
  if (!validates(defs.get(name) ?? fail("Unknown schema"), value)) fail(`Invalid ${name}`);
}

// Check JSON nesting and version literals BEFORE parsing. JS cannot recover rounded-away digits
// from an already-decoded caller object; callers with raw frames should pass the original string.
function integralVersion(raw: string): boolean {
  const m = /^(-?)(\d+)(?:\.(\d+))?(?:[eE]([+-]?\d+))?$/.exec(raw);
  if (!m || m[1]) return false;
  const digits = (m[2] + (m[3] ?? "")).replace(/^0+/, "");
  if (!digits) return false;
  const shift = Number(m[4] ?? 0) - (m[3]?.length ?? 0);
  if (!Number.isSafeInteger(shift) || shift > 16 || shift < -digits.length) return false;
  if (shift < 0 && !/^0*$/.test(digits.slice(digits.length + shift))) return false;
  const whole = shift < 0 ? digits.slice(0, digits.length + shift) : digits + "0".repeat(shift);
  return whole.length <= 16 && BigInt(whole || "0") > 0n && BigInt(whole || "0") <= 9007199254740991n;
}
function inspectJSON(text: string, versions: boolean) {
  let depth = 0;
  for (let i = 0; i < text.length; i++) {
    const c = text[i];
    if (c === '"') {
      const start = i++;
      while (i < text.length && text[i] !== '"') { if (text[i] === "\\") i++; i++; }
      const token = text.slice(start, i + 1);
      if (versions && depth <= 2 && (token === '"version"' || token === '"base_version"' || token.includes("\\"))) {
        const name: unknown = JSON.parse(token);
        if (name === "version" || name === "base_version") {
          const rest = text.slice(i + 1);
          const number = /^\s*:\s*(-?\d+(?:\.\d+)?(?:[eE][+-]?\d+)?)/.exec(rest);
          if (number && !integralVersion(number[1])) fail("Invalid raw stream version");
        }
      }
    } else if (c === "{" || c === "[") {
      if (++depth > STREAM_LIMITS.depth) fail("Frame nesting limit");
    } else if (c === "}" || c === "]") depth--;
  }
}
function jsonData(v: unknown, depth = 0, ancestors = new Set<object>()) {
  if (typeof v === "string") { if (bytes(v) > STREAM_LIMITS.frame) fail("String limit"); return; }
  if (v === null || typeof v === "boolean" || typeof v === "number" && Number.isFinite(v)) return;
  if (typeof v !== "object" || !v) fail("Non-JSON value");
  if (depth >= STREAM_LIMITS.depth || ancestors.has(v)) fail("Frame nesting/cycle limit");
  if (!array(v) && Object.getPrototypeOf(v) !== Object.prototype && Object.getPrototypeOf(v) !== null) fail("Non-JSON object");
  ancestors.add(v);
  for (const x of Object.values(v)) jsonData(x, depth + 1, ancestors);
  ancestors.delete(v);
}
export function decode(input: unknown, limit: number = STREAM_LIMITS.frame, versions = false): unknown {
  let text: string;
  if (typeof input === "string") text = input;
  else { jsonData(input); text = JSON.stringify(input); }
  if (bytes(text) > limit) fail("Frame byte limit");
  inspectJSON(text, versions);
  const raw: unknown = JSON.parse(text);
  return raw;
}

export function decodeStreamEnvelope(input: unknown): UIStreamServerEnvelope {
  const raw = decode(input, STREAM_LIMITS.frame, true);
  schema("UIStreamServerEnvelope", raw);
  return raw;
}
