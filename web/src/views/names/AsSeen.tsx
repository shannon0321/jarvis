// Two lines as a colleague reads them, live: the person's and the assistant's, which always says whose it is. They keep the last names that
// worked, and stand on the chat's ground, where the person's bubble reads in both themes. Profiles share photos and pixel faces.
import { cx } from "../../ui/atoms";
import { AssistantPhoto } from "../../ui/AssistantAvatar";
import { AssistantFace, PersonAvatar } from "../../ui/Faces";
import { t } from "../../i18n";
import type { Names } from "./use-names";

function Said({ face, name, whose, words, assistant }: { face: React.ReactNode; name?: string; whose?: string; words: string; assistant?: boolean }) {
  return (
    <div className="flex items-start gap-2.5">
      {face}
      <div className="flex min-w-0 flex-col items-start gap-1">
        {/* whose it is takes a line of its own rather than be cut */}
        <span className="flex max-w-full flex-wrap items-baseline gap-x-1.5 text-label">
          {name && <span className="max-w-full truncate font-semibold text-ink">{name}</span>}
          {whose && <span className="max-w-full truncate text-ink-3">{whose}</span>}
        </span>
        {/* an assistant's words are set as its replies are */}
        <p className={cx("rounded-[16px] rounded-tl-[6px] px-3.5 py-2 text-meta leading-relaxed text-ink", assistant ? "bg-surface font-serif shadow-hairline [&:lang(zh)]:font-sans" : "bg-user-bubble")}>{words}</p>
      </div>
    </div>
  );
}

export function AsSeen({ names }: { names: Names }) {
  const { preview, hue } = names;
  return (
    <div data-as-seen className="flex flex-col gap-3.5 bg-page px-5 py-4">
      <Said face={<PersonAvatar name={preview.name} photo={preview.photo || undefined} hue={hue} size={32} />} name={preview.name || t("names.you")} words={t("names.sample_you")} />
      <Said assistant face={preview.assistantPhoto ? <AssistantPhoto src={preview.assistantPhoto} size={32} /> : <AssistantFace face={preview.face} hue={hue} size={32} />}
        // without a name yet, whose it is says it all
        name={preview.assistant || (preview.name ? undefined : t("names.your_assistant"))}
        whose={preview.name ? t("sidebar.owner_assistant", { person: preview.name }) : undefined} words={t("names.sample_assistant")} />
      {preview.standIn && <p data-stand-in className="text-label text-ink-3">{t("names.preview_butler")}</p>}
    </div>
  );
}
