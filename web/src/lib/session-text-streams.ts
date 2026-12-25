import type { SessionTextPatch } from "./types";

const utf8 = new TextEncoder();

export class SessionTextStreams {
  private readonly bySession = new Map<string, { text: string; bytes: number }>();

  apply(key: string, offset: unknown, text: unknown, more: SessionTextPatch["more"]): string | undefined {
    const base = offset === 0 ? { text: "", bytes: 0 } : this.bySession.get(key);
    if (!base || offset !== base.bytes || typeof text !== "string") {
      this.bySession.delete(key);
      return;
    }
    base.text += text;
    base.bytes += utf8.encode(text).length;
    if (base.bytes || more) this.bySession.set(key, base);
    else this.bySession.delete(key);
    return more ? undefined : base.text;
  }

  drop(key: string) { this.bySession.delete(key); }
  clear() { this.bySession.clear(); }
}
