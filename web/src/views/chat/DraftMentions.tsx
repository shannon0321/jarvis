import { Fragment, useLayoutEffect, useRef, type RefObject } from "react";
import { cx } from "../../ui/atoms";
import { hanLang } from "../../lib/fonts";
import { linkedMentionRanges } from "../../lib/inline-mentions";

/** Paints the highlight beneath the native textarea, which keeps its text, caret, selection and IME. */
export function DraftMentions({ input, text, ranges, metrics, imeComposing = false }: {
  input: RefObject<HTMLTextAreaElement | null>;
  text: string;
  ranges: ReturnType<typeof linkedMentionRanges>;
  metrics: string;
  imeComposing?: boolean;
}) {
  const layer = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    const field = input.current;
    const mirror = layer.current;
    if (!field || !mirror) return;
    const scroll = () => {
      mirror.scrollTop = field.scrollTop;
      mirror.scrollLeft = field.scrollLeft;
    };
    scroll();
    field.addEventListener("scroll", scroll, { passive: true });
    return () => field.removeEventListener("scroll", scroll);
  }, [input, text, ranges.length]);
  if (!ranges.length) return null;

  return (
    <div
      ref={layer}
      aria-hidden="true"
      lang={hanLang(text)}
      data-composer-mirror
      className={cx(metrics, "composer-mirror pointer-events-none absolute inset-0", imeComposing ? "text-transparent" : "text-ink")}
    >
      {ranges.map(({ start, end, task }, i) => (
        <Fragment key={start}>
          {text.slice(ranges[i - 1]?.end ?? 0, start)}
          <span
            data-draft-session-mention={!task || undefined}
            data-draft-task-mention={task || undefined}
            className={
              "composer-mention rounded-chip [box-decoration-break:clone] " +
              (imeComposing ? "text-transparent" : "text-accent-ink")
            }
          >
            {text.slice(start, end)}
          </span>
        </Fragment>
      ))}
      {text.slice(ranges.at(-1)?.end)}{text.endsWith("\n") && "\u200b"}
    </div>
  );
}
