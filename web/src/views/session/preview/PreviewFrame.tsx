// Live dev server preview frame: WebSocket stream, canvas rendering, input wiring, and element picking.
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { api, ApiError, enc, errorText } from "../../../lib/api";
import { addCodeComment, commentKey } from "../../../lib/comment-target";
import { sendDraft } from "../../../lib/drafts";
import { elementQuote, parseBinary, parsePreviewMessage, previewSocketURL, type PickedElement, type PreviewMessage } from "../../../lib/preview";
import { addressOf } from "../../../lib/preview-link";
import { copyQuietly } from "../../../lib/clipboard";
import { hasFinePointer } from "../../../lib/viewport";
import { Button, cx, Spinner, toast } from "../../../ui/atoms";
import { t } from "../../../i18n";
import { LineBox } from "../files/LineComment";
import { fitViewport, previewSize, reconnectDelayMs, shotFileName, type Bar, type Conn, type PageState } from "./model";
import { PreviewBar, PreviewStopped } from "./PreviewBar";
import { PreviewToolbar } from "./PreviewToolbar";
import { usePreviewInput } from "./use-preview-input";

/** One server shown: the socket, the picture, the input and the bars around them. */
export function PreviewFrame({ mid, sid, cwd, port, path, machineName, onPath, onGone }: {
  mid: string;
  sid: string;
  cwd: string;
  port: number;
  path: string;
  machineName: string;
  onPath: (path: string) => void;
  onGone: () => void;
}) {
  const box = useRef<HTMLDivElement>(null);
  const canvas = useRef<HTMLCanvasElement>(null);
  const keys = useRef<HTMLTextAreaElement>(null);
  const addressField = useRef<HTMLInputElement>(null);
  const sock = useRef<WebSocket | null>(null);
  const [conn, setConn] = useState<Conn>({ kind: "connecting" });
  const [page, setPage] = useState<PageState>({ url: "", title: "", loading: true, back: false, forward: false });
  const [address, setAddress] = useState(path);
  const [editing, setEditing] = useState(false);
  const [phone, setPhone] = useState(false);
  const [picking, setPicking] = useState(false);
  const [picked, setPicked] = useState<PickedElement | null>(null);
  const [bar, setBar] = useState<Bar | null>(null);
  const [area, setArea] = useState<{ w: number; h: number } | null>(null);
  const [drawn, setDrawn] = useState(false);
  const pageSize = useRef({ w: 1, h: 1 });
  const at = useRef(path);
  const shots = useRef(new Map<number, boolean>());
  const shotSeq = useRef(0);
  const [reconnect, setReconnect] = useState(0);
  const key = commentKey(mid, sid);

  const send = useCallback((m: Record<string, unknown>) => {
    const s = sock.current;
    if (s?.readyState === WebSocket.OPEN) s.send(JSON.stringify(m));
  }, []);

  // the page's size: the panel's (desktop) or a phone's, in CSS pixels
  const size = useMemo(() => previewSize(area, phone, window.devicePixelRatio || 1), [area, phone]);
  const sizeNow = useRef(size);
  sizeNow.current = size;

  useLayoutEffect(() => {
    const el = box.current;
    if (!el) return;
    const ro = new ResizeObserver(([e]) => setArea({ w: e.contentRect.width, h: e.contentRect.height }));
    ro.observe(el);
    return () => ro.disconnect();
  }, []);

  // the socket: opened once the panel's size is known, opened again after it drops (1, 2, 4, 8, 15 s)
  const ready = size !== null;
  useEffect(() => {
    if (!ready) return;
    let gone = false;
    let tries = 0;
    let timer: ReturnType<typeof setTimeout>;
    const open = async () => {
      // the hub lets a port be shown once the user opened it (an agent's always): this is that open
      try {
        await api(`/machines/${enc(mid)}/ports/${port}/open`, { method: "POST" });
      } catch (e) {
        if (gone) return;
        if (e instanceof ApiError && e.status === 404) {
          setConn({ kind: "error", code: "port_gone", error: errorText(e) });
          return;
        }
        if (e instanceof ApiError && e.status === 503) {
          setConn({ kind: "error", code: "offline", error: errorText(e) });
          return;
        }
      }
      if (gone) return;
      const s = new WebSocket(previewSocketURL(location, mid, port, at.current, sizeNow.current!));
      s.binaryType = "arraybuffer";
      sock.current = s;
      let refused = false;
      s.onopen = () => setConn((c) => (c.kind === "error" ? c : { kind: "open" }));
      s.onmessage = (ev: MessageEvent<unknown>) => {
        if (sock.current !== s) return;
        const { data } = ev;
        if (data instanceof ArrayBuffer) {
          const b = parseBinary(data);
          if (b?.kind === "frame") void draw(b.data, b.w, b.h, s).then((ok) => {
            if (ok && s.readyState === WebSocket.OPEN) s.send(JSON.stringify({ t: "ack", seq: b.seq }));
          });
          else if (b?.kind === "shot" && shots.current.delete(b.id)) addShot(b.data);
          return;
        }
        const m = typeof data === "string" ? parsePreviewMessage(data) : undefined;
        if (!m) return;
        if (m.t === "ready") tries = 0;
        if (m.t === "error") refused = true;
        onMessage(m);
      };
      s.onclose = () => {
        if (sock.current === s) sock.current = null;
        if (gone || refused) return;
        tries++;
        setConn({ kind: "lost", tries });
        timer = setTimeout(open, reconnectDelayMs(tries));
      };
    };
    void open();
    return () => {
      gone = true;
      clearTimeout(timer);
      sock.current?.close();
      sock.current = null;
    };
    // a new socket for another server, or after "Try again"; a new size goes as a message
  }, [ready, mid, port, reconnect]);

  // a new size (the panel resized, Desktop ⇄ Phone) goes to the page, settled first
  useEffect(() => {
    if (!size) return;
    const id = setTimeout(() => send({ t: "size", ...size }), 150);
    return () => clearTimeout(id);
  }, [size, send]);

  const draw = async (data: Uint8Array, w: number, h: number, source: WebSocket) => {
    const c = canvas.current;
    if (!c) return false;
    let bmp: ImageBitmap;
    try {
      bmp = await createImageBitmap(new Blob([data as BlobPart], { type: "image/jpeg" }));
    } catch {
      return false;
    }
    if (sock.current !== source) {
      bmp.close();
      return false;
    }
    if (c.width !== bmp.width || c.height !== bmp.height) {
      c.width = bmp.width;
      c.height = bmp.height;
    }
    c.getContext("2d")?.drawImage(bmp, 0, 0);
    bmp.close();
    pageSize.current = { w, h };
    setDrawn(true);
    return true;
  };

  const addShot = (png: Uint8Array) => {
    let bin = "";
    for (let i = 0; i < png.length; i += 0x8000) bin += String.fromCharCode(...png.subarray(i, i + 0x8000));
    const name = shotFileName();
    if (key && sendDraft(key, { type: "image", image: { name, mime: "image/png", data: btoa(bin) } })) {
      toast(t("preview.shot_added"), "ok");
      return;
    }
    // no message box to take it: saved instead
    const a = document.createElement("a");
    a.href = URL.createObjectURL(new Blob([png as BlobPart], { type: "image/png" }));
    a.download = name;
    a.click();
    setTimeout(() => URL.revokeObjectURL(a.href), 10_000);
    toast(t("preview.shot_saved"), "ok");
  };

  const editingNow = useRef(editing);
  editingNow.current = editing;

  const onMessage = (m: PreviewMessage) => {
    switch (m.t) {
      case "page":
        setPage(m);
        if (m.url) {
          const a = addressOf(m.url, port);
          at.current = a.startsWith("/") ? a : at.current;
          if (!editingNow.current) setAddress(a);
          if (a.startsWith("/")) onPath(a);
        }
        setBar((b) => (b?.kind === "failed" || b?.kind === "crashed" ? null : b));
        break;
      case "external":
        setBar({ kind: "external", url: m.url });
        break;
      case "failed":
        setBar({ kind: "failed", url: m.url, error: m.error });
        break;
      case "crashed":
        setBar({ kind: "crashed" });
        break;
      case "notice":
        setBar({ kind: "notice", code: m.code });
        break;
      case "dialog":
        setBar({ kind: "dialog", dialog: m });
        break;
      case "dialog_closed":
        setBar((b) => (b?.kind === "dialog" ? null : b));
        break;
      case "pick":
        setPicking(m.on);
        break;
      case "picked":
        setPicking(false);
        setPicked(m);
        break;
      case "pick_failed":
        setPicking(false);
        toast(t("preview.pick_failed"), "error");
        break;
      case "shot_failed":
        shots.current.delete(m.id);
        toast(t("preview.shot_failed", { error: m.error }), "error");
        break;
      case "copied":
        void copyQuietly(m.text);
        break;
      case "error":
        setConn({ kind: "error", code: m.code, error: m.error });
        break;
      case "closed":
        setConn({ kind: "closed" });
        break;
    }
  };

  const focusKeys = () => keys.current?.focus({ preventScroll: true });
  const togglePick = (on: boolean) => {
    setPicking(on);
    send({ t: "pick", on });
    // for Esc; a touch screen cancels with the bar's button instead of a keyboard
    if (on && hasFinePointer()) focusKeys();
  };
  const input = usePreviewInput({
    canvas,
    focusKeys,
    pageSize,
    open: conn.kind === "open",
    picking,
    send,
    onCancelPick: () => togglePick(false),
  });
  const shoot = (full: boolean) => {
    const id = ++shotSeq.current;
    shots.current.set(id, true);
    send({ t: "shot", id, full });
  };
  const go = (s: string) => {
    const v = s.trim();
    if (!v) return;
    setEditing(false);
    send({ t: "nav", url: v });
    // a touch screen puts its keyboard away instead
    if (hasFinePointer()) focusKeys();
    else addressField.current?.blur();
  };

  const lost = conn.kind === "lost";
  const stopped = conn.kind === "error" || conn.kind === "closed";
  const fit = useMemo(() => fitViewport(area, size), [area, size]);

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <PreviewToolbar
        open={conn.kind === "open"}
        page={page}
        address={address}
        addressField={addressField}
        phone={phone}
        picking={picking}
        hasCommentBox={Boolean(key)}
        onAddressChange={setAddress}
        onAddressFocus={() => setEditing(true)}
        onAddressBlur={() => {
          setEditing(false);
          setAddress(addressOf(page.url, port) || at.current);
        }}
        onGo={go}
        onSend={send}
        onTogglePhone={() => setPhone((p) => !p)}
        onTogglePick={togglePick}
        onShoot={shoot}
      />
      {bar && <PreviewBar bar={bar} onClose={() => setBar(null)} send={send} />}
      <div ref={box} className={cx("relative flex min-h-0 flex-1 items-center justify-center overflow-hidden", phone ? "bg-inset p-4" : "bg-page")}>
        <canvas
          ref={canvas}
          tabIndex={-1}
          aria-label={t("preview.page_label", { title: page.title || `localhost:${port}` })}
          onPointerDown={input.onPointerDown}
          onPointerMove={input.onPointerMove}
          onPointerUp={input.onPointerUp}
          onPointerCancel={input.onPointerCancel}
          onContextMenu={(e) => e.preventDefault()}
          className={cx(
            "block touch-none bg-white focus-ring focus-ring-inset transition-opacity duration-200 select-none",
            phone && "rounded-[18px] shadow-overlay",
            picking ? "cursor-crosshair" : "cursor-default",
            (lost || stopped) && drawn && "opacity-40",
            !drawn && "opacity-0",
          )}
          style={fit ? { width: fit.w, height: fit.h } : undefined}
          data-preview-canvas
        />
        {/* the keyboard's target: typed keys, an input method's text and a paste go to the page from here */}
        <textarea
          ref={keys}
          aria-label={t("preview.keyboard_label")}
          autoCapitalize="off"
          autoCorrect="off"
          spellCheck={false}
          className="pointer-events-none absolute top-0 left-0 size-px resize-none opacity-0"
          onKeyDown={(e) => input.onKey(e, "down")}
          onKeyUp={(e) => input.onKey(e, "up")}
          onPaste={(e) => {
            const text = e.clipboardData.getData("text/plain");
            e.preventDefault();
            if (text) send({ t: "text", text });
          }}
          onCompositionEnd={(e) => {
            if (e.data) send({ t: "text", text: e.data });
            e.currentTarget.value = "";
          }}
          onInput={(e) => {
            // a phone's keyboard types without key codes: what landed here goes as text
            const el = e.currentTarget;
            if ((e.nativeEvent as InputEvent).isComposing || !el.value) return;
            send({ t: "text", text: el.value });
            el.value = "";
          }}
        />
        {!drawn && !stopped && (
          <div className="absolute inset-0 flex flex-col items-center justify-center gap-2 text-[12.5px] text-ink-3">
            <Spinner />
            {t("preview.connecting", { machine: machineName })}
          </div>
        )}
        {lost && (
          <div className="absolute top-3 left-1/2 flex -translate-x-1/2 items-center gap-2 rounded-full bg-surface px-3 py-1.5 text-[12px] text-ink-2 shadow-overlay" data-preview-lost>
            <Spinner />
            {t("preview.reconnecting")}
          </div>
        )}
        {stopped && (
          <div className="absolute inset-0 flex bg-page/80">
            <PreviewStopped conn={conn} port={port} machineName={machineName} onRetry={() => {
              setConn({ kind: "connecting" });
              setReconnect((n) => n + 1);
            }} onGone={onGone} />
          </div>
        )}
      </div>
      {picked && key && (
        <LineBox
          where={`${picked.selector} · ${addressOf(picked.url, port)}`}
          onCancel={() => setPicked(null)}
          onAdd={(body) => {
            addCodeComment(key, elementQuote(picked, { mid, sid, cwd, port }), body);
            setPicked(null);
          }}
        />
      )}
      {picked && !key && (
        <div className="flex shrink-0 items-center gap-2 border-t border-line px-3 py-2 text-[12px] text-ink-3">
          <span className="min-w-0 flex-1 truncate">{t("preview.no_box")}</span>
          <Button tone="quiet" onClick={() => setPicked(null)}>
            {t("preview.cancel")}
          </Button>
        </div>
      )}
    </div>
  );
}
