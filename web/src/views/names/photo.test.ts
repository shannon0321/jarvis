// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from "vitest";
import type { PickedImage } from "../../lib/look-upload";
import { photoFrom } from "./photo";

/** A canvas that draws nowhere, whose JPEG is as long as `bytes` says for each quality. */
function canvas(bytes: (quality: number) => number) {
  const drawn: unknown[][] = [];
  const made: HTMLCanvasElement[] = [];
  const create = document.createElement.bind(document);
  vi.spyOn(document, "createElement").mockImplementation((tag: string) => {
    const element = create(tag);
    if (tag === "canvas") {
      made.push(element as HTMLCanvasElement);
      Object.assign(element, {
        getContext: () => ({ fillRect: () => {}, drawImage: (...args: unknown[]) => drawn.push(args) }),
        toDataURL: (type: string, quality: number) => `data:${type};base64,${"A".repeat(bytes(quality))}`,
      });
    }
    return element;
  });
  return { drawn, made };
}
const picture = (w: number, h: number) => {
  const release = vi.fn();
  return { read: async (): Promise<PickedImage> => ({ source: {} as CanvasImageSource, size: { w, h }, release }), release };
};
const file = new Blob(["x"]);

afterEach(() => vi.restoreAllMocks());

describe("a photo", () => {
  it("is the middle square of the picture, at 160 px", async () => {
    const { drawn, made } = canvas(() => 100);
    const chosen = picture(800, 600);
    expect(await photoFrom(file, chosen.read)).toMatch(/^data:image\/jpeg;base64,A{100}$/);
    expect([made[0].width, made[0].height]).toEqual([160, 160]);
    expect(drawn).toEqual([[{}, 100, 0, 600, 600, 0, 0, 160, 160]]);
    expect(chosen.release).toHaveBeenCalledOnce();
  });

  it("is never under the smallest side that is kept", async () => {
    const { made } = canvas(() => 100);
    await photoFrom(file, picture(20, 30).read);
    expect(made[0].width).toBe(64);
  });

  it("gives up quality until the whole address is at most 32 KB", async () => {
    canvas((quality) => Math.round(quality * 45_000));
    const url = await photoFrom(file, picture(800, 800).read);
    expect(url.length).toBeLessThanOrEqual(32 * 1024);
    expect(url.length).toBeGreaterThan(30_000);
  });

  it("says so when no quality is small enough, and lets the picture go all the same", async () => {
    canvas(() => 100_000);
    const chosen = picture(800, 800);
    await expect(photoFrom(file, chosen.read)).rejects.toThrow("too large");
    expect(chosen.release).toHaveBeenCalledOnce();
  });
});
