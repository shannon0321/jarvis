import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { DEFAULT_IMAGE_LIMITS } from "./image-limits";
import { fitPicture } from "./image-scale";

// Decoding and encoding are stubbed. The scaler only needs dimensions, type and byte count.
vi.mock("./attachments", () => ({ imagePayload: async (b: Blob) => ({ mime: b.type, data: String(b.size) }) }));
const picture = (type: string, size: number) => ({ type, size }) as Blob;
const limit = DEFAULT_IMAGE_LIMITS.image_bytes;

describe("fitPicture", () => {
  const decode = vi.fn();
  const encode = vi.fn<(width: number, height: number, quality: number) => number>();
  beforeEach(() => {
    vi.stubGlobal("createImageBitmap", decode.mockReset());
    encode.mockReset().mockReturnValue(limit);
    vi.stubGlobal("document", {
      createElement: (tag: string) => {
        expect(tag).toBe("canvas");
        return {
          width: 0, height: 0,
          getContext: () => ({ fillRect() {}, drawImage() {} }),
          toBlob(done: BlobCallback, type: string, quality: number) {
            done(picture(type, encode(this.width, this.height, quality)));
          },
        };
      },
    });
  });
  afterEach(() => vi.unstubAllGlobals());

  it("passes through a PNG exactly at both limits and releases its bitmap", async () => {
    const close = vi.fn();
    decode.mockResolvedValue({ width: 1568, height: 784, close });
    expect(await fitPicture(picture("image/png", limit), DEFAULT_IMAGE_LIMITS)).toEqual({ mime: "image/png", data: String(limit) });
    expect(encode).not.toHaveBeenCalled();
    expect(close).toHaveBeenCalledOnce();
  });

  it("scales a camera photo to 1568 on its long side as a JPEG at 0.75", async () => {
    decode.mockResolvedValue({ width: 4032, height: 3024, close() {} });
    const fit = await fitPicture(picture("image/heic", limit + 1), DEFAULT_IMAGE_LIMITS);
    expect(fit?.mime).toBe("image/jpeg");
    expect(encode).toHaveBeenCalledExactlyOnceWith(1568, 1176, 0.75);
  });

  it("tries lower quality, then 1280, and accepts only a small enough final JPEG", async () => {
    const close = vi.fn();
    decode.mockResolvedValue({ width: 1000, height: 2000, close });
    const png = picture("image/png", limit + 1);
    encode.mockReturnValueOnce(limit + 1).mockReturnValueOnce(limit + 1);
    expect(await fitPicture(png, DEFAULT_IMAGE_LIMITS)).toEqual({ mime: "image/jpeg", data: String(limit) });
    expect(encode.mock.calls).toEqual([[784, 1568, 0.75], [784, 1568, 0.6], [640, 1280, 0.6]]);
    encode.mockClear().mockReturnValue(limit + 1);
    expect(await fitPicture(png, DEFAULT_IMAGE_LIMITS)).toBeNull();
    expect(encode).toHaveBeenCalledTimes(3);
    expect(close).toHaveBeenCalledTimes(2);
  });

  it("gives up on a picture the page cannot read", async () => {
    decode.mockRejectedValue(new Error("unsupported"));
    expect(await fitPicture(picture("image/heic", 10), DEFAULT_IMAGE_LIMITS)).toBeNull();
    expect(encode).not.toHaveBeenCalled();
  });
});
