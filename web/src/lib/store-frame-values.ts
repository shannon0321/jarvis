import type { Interaction, Machine, MeshHub } from "./types";
import { boolean, id, list, number, oneOf, optionalFields, record, shape, string } from "./wire-guards";

const strings = list(string);

const machineFields = {
  name: string, online: boolean, manager: string, error: string, hostname: string, home: string,
  hub_id: string, hub_name: string, machine_uid: string, last_seen: string,
  system: record, computer: record, browser: record, link_switch: record, route: record,
  engines: list((v): v is NonNullable<Machine["engines"]>[number] =>
    record(v) && id(v.id) && string(v.name) && boolean(v.available) && optionalFields(v, { version: string })),
};
type MachineRow = Omit<Machine, "online" | "name"> & Partial<Pick<Machine, "online" | "name">>;
const isMachineList = list((value): value is MachineRow => record(value) && id(value.id) && optionalFields(value, machineFields));
const completeMachine = (row: MachineRow): row is Machine => row.name !== undefined && row.online !== undefined;

export function decodeMachines(value: unknown): Machine[] | undefined {
  if (!isMachineList(value)) return;
  return value.map((row) => completeMachine(row) ? row : { ...row, name: row.name ?? "", online: row.online ?? false });
}

const isMeshHub = shape<MeshHub>({ hub_id: id, name: string }, { online: boolean, self: boolean, endpoints: strings });
export function decodeMesh(value: unknown): MeshHub[] {
  return record(value) && Array.isArray(value.hubs) ? value.hubs.filter(isMeshHub) : [];
}

const option = (v: unknown) => record(v) && string(v.label) && optionalFields(v, { description: string, action: string });
const question = (v: unknown) => record(v) && string(v.question) && optionalFields(v, {
  header: string, recommend: string, multi_select: boolean,
  options: (options) => options === null || (Array.isArray(options) && options.every(option)),
});
const dialog = (v: unknown) => record(v) && optionalFields(v, {
  rev: string, question: string, multi: boolean,
  options: (options) => Array.isArray(options) && options.every((o) => record(o) && string(o.key) && string(o.label)),
  steps: (steps) => Array.isArray(steps) && steps.every((s) => record(s) && string(s.label) && boolean(s.done)),
});
const connection = (v: unknown) => record(v) && string(v.operation) && string(v.digest) && string(v.issuer) &&
  string(v.manager) && string(v.action) && string(v.peer) && string(v.name) && string(v.binding) &&
  string(v.trust) && number(v.open) && optionalFields(v, {
    choices: (choices) => Array.isArray(choices) && choices.every((c) =>
      record(c) && string(c.hint) && string(c.created) && string(c.digest)),
  });

const interactionFields = {
  manager: string, created_at: string, expires_at: string, tool_use_id: string, folded_under: string,
  folded_side: string, deadline: string, assistant_question: string, can_cancel: boolean,
  session_title: string, cwd: string, interactive_terminal_id: string, tool_name: string, tool_input: record,
  plan: string, summary: string, screen: string, secret: boolean, delegating: boolean,
  push_level: string, always_keys: strings, always_scope: string, always_honored: boolean, always_label: string,
  questions: (v: unknown) => Array.isArray(v) && v.every(question),
  dialog, connection, delegate: record,
  elicitation: (v: unknown) => record(v) && string(v.mode) && optionalFields(v, { requested_schema: record, url: string }),
  fields: (v: unknown) => Array.isArray(v) && v.every((f) =>
    record(f) && string(f.key) && string(f.label) && optionalFields(f, { secret: boolean })),
};
const interactionKind = oneOf("question", "plan", "permission", "screen", "elicitation");
/** A script's question (`personad ask`) belongs to no session: its `session_id` is "". */
export function isInteraction(value: unknown): value is Interaction {
  return record(value) && id(value.id) && id(value.machine_id) && string(value.session_id)
    && interactionKind(value.kind) && optionalFields(value, interactionFields);
}
