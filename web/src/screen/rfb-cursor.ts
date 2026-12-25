import RFB from "@novnc/novnc";

// LibVNCServer/TightVNC and Apple's Screen Sharing encode the hotspot position
// in the rectangle header. These rectangles have no pixel data.
export const POINTER_POSITION = -232;
export const APPLE_POINTER_POSITION = 1100;

export type Point = { x: number; y: number };
export type Shape = { rgba: Uint8Array; hotX: number; hotY: number; width: number; height: number };
export type SentPointer = Point & { mask: number };

const screens = new WeakMap<object, ScreenRFB>();
let installed = false;

// noVNC does not expose extension or sent-pointer events. Extend its message
// table once, with each registration scoped to the socket that asked for it.
function installMessages() {
  if (installed) return;
  const messages = RFB.messages;
  const sendEncodings = messages.clientEncodings;
  messages.clientEncodings = (sock, encodings) => {
    sendEncodings(sock, screens.has(sock) ? [...encodings, POINTER_POSITION, APPLE_POINTER_POSITION] : encodings);
  };
  for (const name of ["pointerEvent", "extendedPointerEvent"] as const) {
    const send = messages[name];
    messages[name] = (sock, x, y, mask) => {
      send(sock, x, y, mask);
      const sent = name === "pointerEvent" ? mask & 0x7f : mask;
      screens.get(sock)?.dispatchEvent(new CustomEvent<SentPointer>("screenpointerinput", { detail: { x, y, mask: sent } }));
    };
  }
  installed = true;
}

export class ScreenRFB extends RFB {
  remotePoint: Point | null = null;
  remoteShape: Shape | null = null;
  private cursorCSS: string | undefined;

  override get viewOnly(): boolean { return super.viewOnly; }
  override set viewOnly(on: boolean) {
    super.viewOnly = on;
    this._refreshCursor();
  }

  protected override _connect() {
    // This hook runs before noVNC attaches its cursor. ScreenRFB owns the
    // canvas CSS, and touch input uses the hotspot feedback inside the screen.
    this._cursor = { attach() {}, detach() {}, move() {} };
    super._connect();
  }

  protected override _refreshCursor() {
    const shape = this.remoteShape;
    if (shape && !this.viewOnly && !this.cursorCSS) {
      const image = document.createElement("canvas");
      image.width = shape.width;
      image.height = shape.height;
      const ctx = image.getContext("2d");
      if (ctx) {
        ctx.putImageData(new ImageData(new Uint8ClampedArray(shape.rgba), shape.width, shape.height), 0, 0);
        this.cursorCSS = `url("${image.toDataURL()}") ${shape.hotX} ${shape.hotY}, default`;
      }
    }
    this._canvas.style.cursor = (!this.viewOnly && this.cursorCSS) || "default";
  }

  protected override _sendEncodings() {
    installMessages();
    screens.set(this._sock, this);
    super._sendEncodings();
  }

  protected override _handleRect(): boolean {
    const { encoding, x, y } = this._FBU;
    if (encoding !== POINTER_POSITION && encoding !== APPLE_POINTER_POSITION) return super._handleRect();
    this.remotePoint = { x, y };
    this.dispatchEvent(new Event("screencursor"));
    return true;
  }

  protected override _updateCursor(rgba: Uint8Array, hotX: number, hotY: number, width: number, height: number) {
    this.remoteShape = rgba.some((value, i) => i % 4 === 3 && value > 0) ? { rgba, hotX, hotY, width, height } : null;
    this.cursorCSS = undefined;
    this._refreshCursor();
    this.dispatchEvent(new Event("screencursor"));
  }
}
