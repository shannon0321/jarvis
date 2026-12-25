// When hardware video paints the screen, keep a one-pixel RFB subscription
// so cursor metadata still arrives. noVNC 1.7 routes request and continuous
// updates through this message table. Only the socket showing video is limited.

type Update = (sock: object, flag: boolean, x: number, y: number, w: number, h: number) => void;
type Messages = { fbUpdateRequest: Update; enableContinuousUpdates: Update };

const limited = new WeakSet<object>();
const installed = new WeakSet<Messages>();

function install(m: Messages) {
  if (installed.has(m)) return;
  const request = m.fbUpdateRequest, continuous = m.enableContinuousUpdates;
  m.fbUpdateRequest = (sock, incremental, x, y, w, h) => {
    if (limited.has(sock)) request(sock, incremental, 0, 0, 1, 1);
    else request(sock, incremental, x, y, w, h);
  };
  m.enableContinuousUpdates = (sock, enable, x, y, w, h) => {
    if (enable && limited.has(sock)) continuous(sock, true, 0, 0, 1, 1);
    else continuous(sock, enable, x, y, w, h);
  };
  installed.add(m);
}

/** On fallback to RFB, refresh the full picture before relying on its pixels again. */
export function limitPictureUpdates(rfb: object, on: boolean): boolean {
  const m = (rfb.constructor as { messages?: Messages }).messages;
  const { _sock: sock, _fbWidth: w, _fbHeight: h, _enabledContinuousUpdates: continuous } = rfb as {
    _sock?: object; _fbWidth?: number; _fbHeight?: number; _enabledContinuousUpdates?: boolean;
  };
  if (!sock || !m || !w || !h) return false;
  if (limited.has(sock) === on) return true;
  install(m);
  if (on) limited.add(sock);
  else limited.delete(sock);
  if (continuous) m.enableContinuousUpdates(sock, true, 0, 0, w, h);
  if (!continuous || !on) m.fbUpdateRequest(sock, false, 0, 0, w, h);
  return true;
}
