// The owner's picture and name beside the assistant's face and name, one form for Settings › Names and the welcome page. A person is round and
// an assistant a rounded square; the two are told apart by shape before anything else.
import { useId, useRef } from "react";
import { shownName } from "../../lib/managers";
import { AssistantAvatar, AssistantPhoto } from "../../ui/AssistantAvatar";
import { Button, cx } from "../../ui/atoms";
import { PersonAvatar } from "../../ui/Faces";
import { t } from "../../i18n";
import { LookPicture, PersonaPicker } from "../assistant/PersonaPicker";
import type { NameProblem } from "./name-rules";
import type { Names, Picture, Refusal } from "./use-names";

const FIELD = "h-8 pointer-coarse:min-h-11 w-full scroll-mb-20 rounded-control bg-field px-3 text-reading text-ink shadow-inset-field outline-none placeholder:text-ink-3 focus:shadow-[inset_0_0_0_1px_var(--accent)] disabled:opacity-60";
const COLUMN = "flex min-w-0 flex-1 flex-col items-center gap-3 px-5 py-5";

/** What a field says is wrong with it: the refusal it was saved to, else what typing it shows. */
function said(who: "you" | "team" | "assistant", word: string, problem: NameProblem | null, refusal: Refusal | undefined): string {
  if (who === "team") return refusal ? t("names.bad_team") : problem === "long" ? t("names.team_long") : problem === "characters" ? t("names.characters") : "";
  if (refusal) return refusal.code === "bad" ? t("names.bad_name") : t(who === "you" ? "names.reserved_you" : "names.reserved_assistant", { name: refusal.word });
  switch (problem) {
    case "empty": return t(who === "you" ? "names.empty_you" : "names.empty_assistant");
    case "reserved": return t(who === "you" ? "names.reserved_you" : "names.reserved_assistant", { name: word });
    case "long": return t("names.long");
    case "characters": return t("names.characters");
    case "same": return t("names.same");
    default: return "";
  }
}

function NameField({ field, label, hint, placeholder, value, problem, disabled, onChange, onEnter }: {
  field: "you" | "team" | "assistant"; label: string; hint: string; placeholder?: string; value: string; problem: string; disabled?: boolean;
  onChange: (value: string) => void; onEnter: () => void;
}) {
  const note = useId();
  return (
    <>
      <label className="flex w-full flex-col gap-1.5">
        <span className="text-meta font-medium text-ink">{label}</span>
        <input data-name={field} className={FIELD} value={value} placeholder={placeholder} disabled={disabled} autoComplete="off" spellCheck={false} enterKeyHint="done"
          aria-invalid={problem ? true : undefined} aria-describedby={note}
          onChange={(e) => onChange(e.target.value)}
          onKeyDown={(e) => {
            // the Enter that ends a composition chooses its word, it saves nothing
            if (e.key !== "Enter" || e.nativeEvent.isComposing) return;
            e.preventDefault();
            onEnter();
          }} />
      </label>
      {/* two lines are kept for it, so that nothing below moves as it comes and goes */}
      {/* Chinese breaks at its punctuation, not inside a phrase */}
      <p id={note} role={problem ? "alert" : undefined} className={cx("min-h-9 w-full text-label leading-normal text-pretty break-keep [overflow-wrap:anywhere]", problem ? "text-red" : "text-ink-3")}>{problem || hint}</p>
    </>
  );
}

function PhotoPicker({ names, field }: { names: Names; field: Picture }) {
  const file = useRef<HTMLInputElement>(null);
  const photo = names.value[field];
  const testId = field === "photo" ? "names-photo" : "names-assistant-photo";
  return (
    <div className="mt-auto flex flex-wrap justify-center gap-2">
      <Button size="sm" icon={photo ? undefined : "image"} busy={names.reading === field} disabled={!!names.reading} testId={testId} onClick={() => file.current?.click()}>
        {photo ? t("names.replace_photo") : t("names.use_photo")}
      </Button>
      {photo && <Button size="sm" tone="quiet" disabled={!!names.reading} onClick={() => names.removePhoto(field)}>{t("names.remove_photo")}</Button>}
      <input ref={file} type="file" accept="image/*" hidden data-photo-file onChange={(e) => {
        const chosen = e.target.files?.[0];
        if (chosen) void names.pickPhoto(field, chosen);
        e.target.value = "";
      }} />
    </div>
  );
}

/** `onEnter`: Return in a field. `team`: the optional team has its field too. */
export function NamesForm({ names, onEnter, team }: { names: Names; onEnter: () => void; team?: boolean }) {
  const { value, touched, problems, refused, edit, record, hue, kept, isDefault } = names;
  return (
    <div data-name-fields className="flex divide-line max-sm:flex-col max-sm:divide-y sm:divide-x">
      <div data-column="you" className={COLUMN}>
        <PersonAvatar name={value.name.trim() || kept.name} photo={value.photo || undefined} hue={hue} size={64} />
        <NameField field="you" label={t("names.your_name")} hint={t("names.your_name_hint")} value={value.name}
          problem={said("you", value.name.trim(), touched.name === undefined ? null : problems.name, refused.name)}
          onChange={(name) => edit({ name })} onEnter={onEnter} />
        {team && names.teams && <NameField field="team" label={t("names.team")} hint={t("names.team_hint")} placeholder={t("names.team_placeholder")} value={value.team}
          problem={said("team", value.team.trim(), touched.team === undefined ? null : problems.team, refused.team)}
          onChange={(value) => edit({ team: value })} onEnter={onEnter} />}
        <PhotoPicker names={names} field="photo" />
      </div>
      <div data-column="assistant" className={COLUMN}>
        {value.assistantPhoto ? <AssistantPhoto src={value.assistantPhoto} size={64} />
          : isDefault ? <LookPicture id={value.face} size={64} />
          : record && <AssistantAvatar id={record.id} name={value.assistant.trim() || shownName(record)} isDefault={false} size={64} />}
        <NameField field="assistant" label={t("names.assistant_name")} hint={t("names.assistant_name_hint")} placeholder={t("names.assistant_placeholder")} value={value.assistant}
          disabled={!record} problem={said("assistant", value.assistant.trim(), touched.assistant === undefined ? null : problems.assistant, refused.assistant)}
          onChange={(assistant) => edit({ assistant })} onEnter={onEnter} />
        {isDefault && (
          <fieldset className="w-full min-w-0" disabled={names.reading === "assistantPhoto"}>
            <PersonaPicker value={value.assistantPhoto ? "" : value.face} onPick={names.pickLook} onUploaded={names.pickLook} onGone={names.forgetLook} />
          </fieldset>
        )}
        {isDefault && names.assistantPhotos && <PhotoPicker names={names} field="assistantPhoto" />}
      </div>
    </div>
  );
}

/** What could not be saved, a line for each part. */
export function Failures({ names }: { names: Names }) {
  if (!names.failures.length) return null;
  return (
    <ul role="alert" data-save-failures className="mr-auto min-w-0 flex-1 text-label leading-relaxed break-words text-red">
      {names.failures.map((failure) => <li key={failure}>{failure}</li>)}
    </ul>
  );
}
