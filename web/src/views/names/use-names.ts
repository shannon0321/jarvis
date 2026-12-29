// The two names, the team, the face and the photo as a form: what stands on the screen is what is in force until the owner changes something, only what
// was changed is sent, and a save that fails in one part says which and keeps what was typed. Settings › Names and the welcome page share it.
import { useRef, useState } from "react";
import { ApiError, errorText } from "../../lib/api";
import { useShownManager } from "../../lib/manager-choice";
import { loadRoster, managerError, managerOf, renameManager, useRoster } from "../../lib/managers";
import { hueOf, photoOf, saveOwner, useOwner } from "../../lib/owner";
import { BUILTIN_PERSONA, isFacePersona } from "../../lib/persona";
import { useStore } from "../../lib/store";
import type { FaceId } from "../../ui/assistant-faces";
import { saveLook, shownLook, usePersona } from "../assistant/Persona";
import { t } from "../../i18n";
import { nameProblem, teamProblem, type NameProblem } from "./name-rules";

interface Draft { name?: string; team?: string; photo?: string; assistant?: string; face?: string }
/** The hub's or the manager's refusal of a name, until the name is edited: `word` is what was sent. */
export interface Refusal { code: "reserved" | "bad"; word: string }

const refusalOf = (e: unknown, word: string): Refusal | undefined => {
  if (!(e instanceof ApiError)) return undefined;
  if (e.code === "reserved_name") return { code: "reserved", word };
  return e.code === "bad_name" ? { code: "bad", word } : undefined;
};

export function useNames() {
  const answered = useStore((s) => Boolean(s.assistant));
  const owner = useOwner();
  const roster = useRoster();
  const record = managerOf(roster, useShownManager());
  const look = usePersona();
  // only the hub's own assistant wears the look: another one has its monogram
  const isDefault = !record || record.id === roster?.default;
  // a manager from before teams sends none, and there is nowhere to keep one
  const teams = typeof owner?.team === "string";
  const current = {
    name: owner?.name ?? "",
    team: owner?.team ?? "",
    photo: photoOf(owner) ?? "",
    // one that was never given a name of its own starts with an empty field, so that nobody saves a stand-in by accident
    assistant: record && !record.unnamed ? record.name : "",
    face: shownLook(look),
  };
  const [draft, setDraft] = useState<Draft>({});
  const value = { name: draft.name ?? current.name, team: draft.team ?? current.team, photo: draft.photo ?? current.photo, assistant: draft.assistant ?? current.assistant, face: draft.face ?? current.face };
  const changed = {
    name: draft.name !== undefined && draft.name.trim() !== current.name,
    team: teams && draft.team !== undefined && draft.team.trim() !== current.team,
    photo: draft.photo !== undefined && draft.photo !== current.photo,
    // a hub without a roster renames nobody
    assistant: Boolean(record) && draft.assistant !== undefined && draft.assistant.trim() !== current.assistant,
    face: isDefault && draft.face !== undefined && draft.face !== current.face,
  };
  const problems: { name: NameProblem | null; team: NameProblem | null; assistant: NameProblem | null } = {
    name: nameProblem(value.name, value.assistant),
    team: teamProblem(value.team),
    assistant: record ? nameProblem(value.assistant, value.name) : null,
  };
  const [refused, setRefused] = useState<{ name?: Refusal; team?: Refusal; assistant?: Refusal }>({});
  const [failures, setFailures] = useState<string[]>([]);
  const [busy, setBusy] = useState(false);
  const saving = useRef(false);

  // what a colleague reads keeps the last names that worked
  const [kept, setKept] = useState({ name: "", assistant: "" });
  const good = { name: problems.name ? kept.name : value.name.trim(), assistant: problems.assistant || !record ? kept.assistant : value.assistant.trim() };
  if (good.name !== kept.name || good.assistant !== kept.assistant) setKept(good);

  const edit = (patch: Draft) => {
    setDraft((d) => ({ ...d, ...patch }));
    setRefused((r) => ({ name: patch.name === undefined ? r.name : undefined, team: patch.team === undefined ? r.team : undefined, assistant: patch.assistant === undefined ? r.assistant : undefined }));
    setFailures([]);
  };
  const forget = (...keys: (keyof Draft)[]) => setDraft((d) => Object.fromEntries(Object.entries(d).filter(([key]) => !keys.includes(key as keyof Draft))));
  /** The parts of the draft that were sent are what is in force now; one typed over meanwhile stays. */
  const done = (sent: Draft, ...keys: (keyof Draft)[]) => setDraft((d) => Object.fromEntries(Object.entries(d).filter(([key, typed]) => !keys.includes(key as keyof Draft) || typed !== sent[key as keyof Draft])));

  /** Saves what changed, one part after another; true when every part went through. `first`: the welcome page, which saves the owner's
   *  name even as it stands, since a name saved in the app is what says that one was chosen. */
  async function save({ first = false } = {}): Promise<boolean> {
    if (saving.current || !owner) return false;
    saving.current = true;
    setBusy(true);
    setFailures([]);
    setRefused({});
    const failed: string[] = [], no: typeof refused = {};
    const words = { name: value.name.trim(), team: value.team.trim(), assistant: value.assistant.trim() };
    const sent = draft;
    const patch = { ...((changed.name || first && !owner.chosen) && { name: words.name }), ...(changed.team && { team: words.team }), ...(changed.photo && { photo: value.photo }) };
    const sends = Object.keys(patch);
    if (sends.length) {
      try {
        await saveOwner(patch);
        done(sent, "name", "team", "photo");
      } catch (e) {
        const refusal = refusalOf(e, words.name);
        if (refusal) no.name = refusal;
        else if (e instanceof ApiError && e.code === "bad_team") no.team = { code: "bad", word: words.team };
        else if (e instanceof ApiError && e.code === "bad_photo") failed.push(t("names.photo_refused"));
        else failed.push(t("team" in patch ? sends.length > 1 ? "names.save_failed_yours" : "names.save_failed_team"
          : sends.length > 1 ? "names.save_failed_name_photo" : "name" in patch ? "names.save_failed_name" : "names.save_failed_photo", { error: errorText(e) }));
      }
    }
    if (changed.assistant && record) {
      try {
        await renameManager(record.id, words.assistant);
        await loadRoster();
        done(sent, "assistant");
      } catch (e) {
        const refusal = refusalOf(e, words.assistant);
        if (refusal) no.assistant = refusal;
        else failed.push(t("names.save_failed_assistant", { error: managerError(e) }));
      }
    }
    if (changed.face) {
      try {
        await saveLook(value.face);
        done(sent, "face");
      } catch (e) {
        failed.push(t("names.save_failed_face", { error: errorText(e) }));
      }
    }
    setFailures(failed);
    setRefused(no);
    setBusy(false);
    saving.current = false;
    return !failed.length && !no.name && !no.team && !no.assistant;
  }

  const dirty = changed.name || changed.team || changed.photo || changed.assistant || changed.face;
  // a face that travels to a colleague is one of the eight; anything else they see as the butler
  const travels: FaceId | undefined = isDefault && (value.face === BUILTIN_PERSONA || isFacePersona(value.face)) ? value.face : undefined;

  return {
    answered,
    /** Whether there is a form: the manager's answer carries an owner. */
    ready: owner !== null,
    hue: hueOf(owner?.hue),
    record,
    isDefault,
    teams,
    value,
    /** What was typed, per field: a field not touched yet says nothing of its problems. */
    touched: draft,
    problems,
    refused,
    failures,
    busy,
    dirty,
    canSave: dirty && !busy && !(changed.name && (problems.name || refused.name)) && !(changed.team && (problems.team || refused.team)) && !(changed.assistant && (problems.assistant || refused.assistant)),
    /** Both names work: what the welcome page needs before it starts. */
    complete: !problems.name && !problems.assistant && !refused.name && !refused.assistant,
    kept,
    preview: { ...kept, photo: value.photo, face: travels ?? BUILTIN_PERSONA, standIn: !travels },
    edit,
    /** The hub chose an uploaded picture: the form follows it. */
    followLook: () => forget("face"),
    /** A deleted picture is nobody's choice any more. */
    forgetLook: (id: string) => { if (draft.face === id) forget("face"); },
    save,
  };
}

export type Names = ReturnType<typeof useNames>;
