import { Suspense, useMemo, useRef, useState, type ReactNode, type RefObject } from "react";
import { t } from "../../i18n";
import type { SlashTarget } from "../../lib/cli-slash-commands";
import { lazyPage } from "../../lib/lazy-page";
import { browserStartKeys } from "../../lib/new-agent";
import { AttachmentTray } from "../../ui/AttachmentTray";
import { cx } from "../../ui/atoms";
import { Icon, type IconName } from "../../ui/icons";
import { BarPlace, ComposerBar } from "../chat/ComposerBar";
import { ForwardBar } from "../chat/ForwardBar";
import { NewAgentSlashField } from "../chat/NewAgentSlashField";
import { ProjectDocumentSource } from "../NewAgentProjectDocument";
import type { useNewAgentDraft } from "./use-new-agent-draft";

const ForwardGroupBar = lazyPage(() => import("../chat/ForwardGroup").then((m) => m.ForwardGroupBar));

type ComposerProps = {
  draft: Pick<ReturnType<typeof useNewAgentDraft>, "prompt" | "setPrompt" | "attachments" | "removeAttachment" | "forwards" | "removeForwards" | "addFiles">;
  input: RefObject<HTMLTextAreaElement | null>;
  slashTarget?: SlashTarget;
  onStart: () => void;
  machineName: string;
  computerMark: IconName;
  folderName: string;
  cwd: string;
  controls: ReactNode;
  focusStep: (step: number) => void;
};

export function NewAgentComposer({ draft, input, slashTarget, onStart, machineName, computerMark, folderName, cwd, controls, focusStep }: ComposerProps) {
  const { prompt, setPrompt, attachments, removeAttachment, forwards, removeForwards, addFiles } = draft;
  const [dragging, setDragging] = useState(false);
  const fileInput = useRef<HTMLInputElement>(null);
  const keys = useMemo(browserStartKeys, []);
  const forward = forwards[0];

  return (
    <div className="@container/composer flex min-w-0 flex-col">
      <div className={cx("flex flex-col gap-1.5 rounded-[16px] border border-line bg-surface px-2.5 py-2 transition-shadow duration-150 focus-within:border-line-strong focus-within:shadow-[0_0_0_1px_var(--accent)]", dragging && "border-accent shadow-[0_0_0_2px_var(--accent)]")}
        onDragOver={(event) => { if (event.dataTransfer.types.includes("Files")) { event.preventDefault(); setDragging(true); } }}
        onDragLeave={(event) => {
          if (!(event.relatedTarget instanceof Node) || !event.currentTarget.contains(event.relatedTarget)) setDragging(false);
        }}
        onDrop={(event) => { setDragging(false); if (event.dataTransfer.files.length) { event.preventDefault(); addFiles(event.dataTransfer.files); } }}>
        {forward && (
          <div className="px-1 pt-1" data-new-agent-forward>
            {forwards.length > 1 ? (
              <Suspense fallback={null}><ForwardGroupBar forwards={forwards} onRemove={removeForwards} /></Suspense>
            ) : (
              <ForwardBar forward={forward.kind === "context" ? { ...forward, attrs: { author: forward.title } } : forward} onRemove={removeForwards} />
            )}
          </div>
        )}
        {attachments.length > 0 && <div className="px-1.5 pt-1"><AttachmentTray attachments={attachments} onRemove={removeAttachment} /></div>}
        <ProjectDocumentSource />
        <div className="flex min-w-0 items-end gap-1.5">
          <input ref={fileInput} type="file" multiple hidden onChange={(event) => {
            if (event.currentTarget.files) addFiles(event.currentTarget.files);
            event.currentTarget.value = "";
          }} />
          <button type="button" aria-label={t("newagent.add_files")} title={t("newagent.attach_hint")} onClick={() => fileInput.current?.click()} className="touch-hit flex size-8 shrink-0 items-center justify-center rounded-[9px] text-ink-3 transition-colors duration-150 hover:bg-hover hover:text-ink">
            <Icon name="plus" size={15} />
          </button>
          <div className="min-w-0 flex-1 py-[3px]">
            <NewAgentSlashField
              target={slashTarget}
              input={input}
              value={prompt}
              onValue={setPrompt}
              onPaste={(event) => { if (event.clipboardData.files.length) { event.preventDefault(); addFiles(event.clipboardData.files); } }}
              onKeyDown={(event) => {
                if (event.nativeEvent.isComposing || event.keyCode === 229) return;
                if (event.key === "Enter" && (event.metaKey || event.ctrlKey)) { event.preventDefault(); onStart(); }
              }}
              rows={2}
              aria-label={t("newagent.first_message")}
              placeholder={keys ? t("newagent.prompt_placeholder_keys", { keys }) : t("newagent.prompt_placeholder")}
              className="w-full resize-none bg-transparent px-1 py-px text-meta leading-relaxed text-ink outline-none placeholder:text-ink-3"
            />
          </div>
        </div>
      </div>
      <ComposerBar place={<BarPlace computer={machineName} computerMark={computerMark} directory={folderName} onComputer={() => focusStep(1)} onOpen={() => focusStep(2)} title={cwd.trim() || undefined} />}>{controls}</ComposerBar>
    </div>
  );
}
