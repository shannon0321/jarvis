import { useId, type CSSProperties } from "react";
import { t } from "../../i18n";
import { chatColumn } from "../../lib/layout";
import { useWidth } from "../../lib/use-width";
import { ResizeHandle } from "../../ui/ResizeHandle";

/** The same width follows a draft through launch and into the conversation. */
export function useChatColumn() {
  const id = useId();
  const width = chatColumn.use();
  return { id, style: { "--chat-column-width": `${width}px` } as CSSProperties };
}

/** The pane limits the drag, never the saved choice. Only the CSS variable changes during a drag. */
export function ChatEdges({ column }: { column: string }) {
  const [box, room] = useWidth<HTMLDivElement>();
  const width = chatColumn.use();
  const shown = chatColumn.fit(width, room);
  const draw = (w: number) => document.getElementById(column)!.style.setProperty("--chat-column-width", `${w === shown ? width : w}px`);
  return (
    <div ref={box} className="pointer-events-none absolute inset-y-0 inset-x-(--chat-gutter) z-1 hidden lg:block">
      {room > chatColumn.min && <div data-chat-edges className="chat-column relative h-full">
        {(["left", "right"] as const).map((edge) => (
          <ResizeHandle key={edge} edge={edge} centered controls={column}
            value={shown} min={chatColumn.min} max={Math.min(chatColumn.max, room)}
            onResize={draw} onCommit={chatColumn.set} onReset={chatColumn.reset}
            label={t("chat-chatview.resize_label")} title={t("sidebar.resize_title")}
            className="chat-edge pointer-events-auto" />
        ))}
      </div>}
    </div>
  );
}
