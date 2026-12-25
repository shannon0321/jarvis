import { expect, it } from "vitest";
import { SystemCursorFrames, systemPointOnFramebuffer } from "./system-cursor";
import cases from "../../../spec/fixtures/screen-cursor/records.json";

it("holds split samples, reads the newest complete hotspot and clears hidden coordinates", () => {
  const input = Uint8Array.from(Buffer.from(cases[0]!.hex + cases[1]!.hex, "hex")).buffer;
  const frames = new SystemCursorFrames();
  expect(frames.push(input.slice(0, 7))).toBeUndefined();
  const hotspot = frames.push(input.slice(7, 21));
  expect(hotspot).toEqual({ x: 320, y: 180, width: 1280, height: 720 });
  expect(systemPointOnFramebuffer(hotspot!, 2560, 1440)).toEqual({ x: 640, y: 360 });
  expect(systemPointOnFramebuffer(hotspot!, 2560, 1600)).toBeNull();
  expect(frames.push(input.slice(21))).toBeNull();
});
