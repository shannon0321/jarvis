// The part of noVNC's RFB (core/rfb.js, @novnc/novnc 1.7) the live screen uses; the package ships no types.
declare module "@novnc/novnc" {
  export default class RFB extends EventTarget {
    /** `urlOrChannel`: a WebSocket URL noVNC opens, or a WebSocket the page opened (noVNC takes it over and closes it). */
    constructor(target: HTMLElement, urlOrChannel: string | WebSocket, options?: { shared?: boolean; credentials?: { username?: string; password?: string }; wsProtocols?: string[] });
    get viewOnly(): boolean;
    set viewOnly(value: boolean);
    scaleViewport: boolean;
    clipViewport: boolean;
    resizeSession: boolean;
    focusOnClick: boolean;
    background: string;
    qualityLevel: number;
    compressionLevel: number;
    /** Pinned noVNC 1.7 hooks for cursor ownership and position rectangles. */
    protected readonly _canvas: HTMLCanvasElement;
    protected _cursor: { attach(canvas: HTMLCanvasElement): void; detach(): void; move(x: number, y: number): void };
    protected readonly _sock: object;
    protected readonly _FBU: { encoding: number | null; x: number; y: number };
    protected _sendEncodings(): void;
    protected _connect(): void;
    protected _refreshCursor(): void;
    protected _handleRect(): boolean;
    protected _updateCursor(rgba: Uint8Array, hotX: number, hotY: number, width: number, height: number): void;
    static messages: {
      clientEncodings(sock: object, encodings: number[]): void;
      pointerEvent(sock: object, x: number, y: number, mask: number): void;
      extendedPointerEvent(sock: object, x: number, y: number, mask: number): void;
    };
    sendCredentials(credentials: { username?: string; password?: string }): void;
    /** A key's press and release (down omitted), or one of them; ignored while viewOnly. */
    sendKey(keysym: number, code: string | null, down?: boolean): void;
    disconnect(): void;
    focus(): void;
  }
}
