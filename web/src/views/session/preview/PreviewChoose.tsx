// Server selection list, launch.json setup guide, and start / custom-port dialogs for the preview panel.
import { useState } from "react";
import { commandLine, LAUNCH_EXAMPLE, previewProblems, type PreviewOption, type PreviewServers } from "../../../lib/preview";
import { Button, copyText, cx, Dialog } from "../../../ui/atoms";
import { Away, Here } from "../../../ui/StatusMark";
import { hasKey, t } from "../../../i18n";
import { Empty } from "../files/parts";
import { parsePortInput, type LiveTarget } from "./model";
import { Words } from "./PreviewBar";

/** No server shown: the ones there are (Start for those not running), or how to add some. */
export function PreviewChoose({ servers, options, canStart, onShow, onStart, onOther }: {
  servers: PreviewServers | null;
  options: PreviewOption[];
  canStart: boolean;
  onShow: (o: LiveTarget) => void;
  onStart: (o: PreviewOption) => void;
  onOther: () => void;
}) {
  const problems = previewProblems(servers);
  if (!options.length) {
    return (
      <div className="flex min-h-0 flex-1 flex-col overflow-y-auto">
        <Empty
          icon="web"
          title={servers?.error ? t("preview.file_error") : t("preview.empty_title")}
          detail={servers?.error ?? <Words>{t("preview.empty_detail")}</Words>}
          action={
            <div className="flex flex-col items-center gap-3">
              {!servers?.error && (
                <pre className="max-w-80 rounded-[8px] bg-inset px-3 py-2 text-left font-mono text-[11.5px] leading-[1.5] text-ink-2 shadow-hairline">{LAUNCH_EXAMPLE}</pre>
              )}
              <div className="flex items-center gap-2">
                {!servers?.error && (
                  <Button icon="copy" onClick={() => void copyText(LAUNCH_EXAMPLE, { done: t("preview.copied_example") })}>
                    {t("preview.copy_example")}
                  </Button>
                )}
                <Button tone="quiet" onClick={onOther}>
                  {t("preview.other_port")}
                </Button>
              </div>
            </div>
          }
        />
        <Problems problems={problems} />
      </div>
    );
  }
  return (
    <div className="flex min-h-0 flex-1 flex-col overflow-y-auto px-3 pt-3 pb-6" style={{ animation: "fade-in 160ms ease-out both" }}>
      <div className="px-1 pb-2 text-[12px] font-medium text-ink-3">{t("preview.choose")}</div>
      <div className="flex flex-col overflow-hidden rounded-[12px] bg-surface shadow-hairline">
        {options.map((o, i) => (
          <div key={o.key} className={cx("flex min-w-0 items-center gap-3 px-3 py-2.5", i > 0 && "border-t border-line")} data-preview-server={o.name}>
            {o.listening ? <Here /> : <Away />}
            <div className="min-w-0 flex-1">
              <div className="truncate text-[13px] font-medium text-ink">
                {o.name} <span className="font-normal text-ink-3">:{o.port}</span>
              </div>
              <div className="truncate font-mono text-[11.5px] text-ink-3">
                {o.listening ? o.title || t("preview.running") : o.command ? commandLine(o) : t("preview.not_running")}
              </div>
            </div>
            {o.listening ? (
              <Button onClick={() => onShow(o)}>{t("preview.open")}</Button>
            ) : o.command && canStart ? (
              <Button icon="play" onClick={() => onStart(o)}>
                {t("preview.start_short")}
              </Button>
            ) : null}
          </div>
        ))}
      </div>
      <button type="button" onClick={onOther} className="mt-2 self-start rounded-[8px] px-2 py-1.5 text-[12.5px] font-medium whitespace-nowrap text-accent-ink focus-ring-inset transition-colors hover:bg-hover">
        {t("preview.other_port")}
      </button>
      <Problems problems={problems} className="" />
    </div>
  );
}

function Problems({ problems, className = "mx-4" }: { problems: ReturnType<typeof previewProblems>; className?: string }) {
  if (!problems.length) return null;
  return (
    <div className={cx(className, "mt-3 flex flex-col gap-1 rounded-[10px] bg-inset px-3 py-2 text-[12px] text-ink-3 shadow-hairline")} data-preview-problems>
      <div className="font-medium text-ink-2">{t("preview.problems")}</div>
      {problems.map((p, i) => (
        <div key={i} className="truncate">
          {p.name || t("preview.unnamed")}: {hasKey(`preview.problem_${p.problem}`) ? t(`preview.problem_${p.problem}`) : p.problem}
        </div>
      ))}
    </div>
  );
}

/** Confirmation dialog before starting a dev server command in the session's terminal workspace. */
export function StartServerDialog({ option, machineName, starting, onClose, onStart }: {
  option: PreviewOption | null;
  machineName: string;
  starting: boolean;
  onClose: () => void;
  onStart: (o: PreviewOption) => void;
}) {
  return (
    <Dialog
      open={Boolean(option)}
      onClose={onClose}
      title={option ? t("preview.start_title", { name: option.name }) : ""}
      footer={
        <>
          <Button tone="quiet" onClick={onClose}>
            {t("preview.cancel")}
          </Button>
          <Button tone="accent" icon="play" busy={starting} onClick={() => option && onStart(option)}>
            {t("preview.start")}
          </Button>
        </>
      }
    >
      {option && (
        <div className="flex flex-col gap-3 text-[13px] leading-relaxed text-ink-2">
          <p>{t("preview.start_explain", { machine: machineName })}</p>
          <pre className="overflow-x-auto rounded-[8px] bg-inset px-3 py-2 font-mono text-[12px] whitespace-pre-wrap text-ink shadow-hairline [overflow-wrap:anywhere]" data-preview-command>
            {commandLine(option)}
          </pre>
          {option.cwd && <p className="text-[12px] text-ink-3">{t("preview.start_in", { cwd: option.cwd })}</p>}
        </div>
      )}
    </Dialog>
  );
}

/** Another port of that computer, typed in. */
export function OtherPortDialog({ open, onClose, onOpen }: { open: boolean; onClose: () => void; onOpen: (port: number) => void }) {
  const [value, setValue] = useState("");
  const port = parsePortInput(value);
  const submit = () => {
    if (port === null) return;
    onClose();
    setValue("");
    onOpen(port);
  };
  return (
    <Dialog
      open={open}
      onClose={onClose}
      title={t("preview.other_title")}
      width={360}
      footer={
        <>
          <Button tone="quiet" onClick={onClose}>
            {t("preview.cancel")}
          </Button>
          <Button tone="accent" disabled={port === null} onClick={submit}>
            {t("preview.open")}
          </Button>
        </>
      }
    >
      <label className="flex items-center gap-2 text-[13px] text-ink-2">
        <span className="font-mono text-ink-3">localhost:</span>
        <input
          autoFocus
          inputMode="numeric"
          value={value}
          onChange={(e) => setValue(e.target.value.replace(/\D/g, "").slice(0, 5))}
          onKeyDown={(e) => e.key === "Enter" && submit()}
          aria-label={t("preview.other_label")}
          placeholder="3000"
          className="h-9 w-28 rounded-[8px] bg-field px-2.5 font-mono text-[13px] text-ink outline-none placeholder:text-ink-3 focus:shadow-[0_0_0_1.5px_var(--accent)]"
        />
      </label>
    </Dialog>
  );
}
