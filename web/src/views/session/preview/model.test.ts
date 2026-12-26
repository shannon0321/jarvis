// @vitest-environment jsdom
import { beforeEach, describe, expect, it } from "vitest";
import { fitViewport, parsePortInput, pickInitialServer, previewSize, reconnectDelayMs, remember, remembered } from "./model";

beforeEach(() => {
  sessionStorage.clear();
});

describe("preview/model", () => {
  it("remembers and validates port memory per session", () => {
    expect(remembered("m1", "s1")).toBeNull();
    remember("m1", "s1", 5173, "/docs");
    expect(remembered("m1", "s1")).toEqual({ port: 5173, path: "/docs" });

    sessionStorage.setItem("persona.preview.m1/bad", JSON.stringify({ port: 0, path: "/" }));
    expect(remembered("m1", "bad")).toBeNull();
    sessionStorage.setItem("persona.preview.m1/missing-path", JSON.stringify({ port: 3000 }));
    expect(remembered("m1", "missing-path")).toEqual({ port: 3000, path: "/" });
  });

  it("picks explicit port, remembered port, or first listening server", () => {
    const res = {
      servers: [
        { name: "api", port: 8080, listening: false },
        { name: "web", port: 5173, listening: true, url: "http://localhost:5173/app" },
      ],
    };
    expect(pickInitialServer(res, undefined, "m1", "s1")).toEqual({ port: 5173, path: "/app", name: "web" });
    expect(pickInitialServer(res, undefined, "m1", "s1", 3000, "/custom")).toEqual({ port: 3000, path: "/custom", name: ":3000" });

    remember("m1", "s1", 5173, "/saved");
    expect(pickInitialServer(res, undefined, "m1", "s1")).toEqual({ port: 5173, path: "/saved", name: "web" });

    remember("m1", "s1", 8080, "/stopped");
    expect(pickInitialServer(res, undefined, "m1", "s1")).toBeNull();
  });

  it("computes desktop and phone preview viewports, letterbox fits, port inputs, and backoff", () => {
    const desktop = previewSize({ w: 640.8, h: 480.2 }, false, 3);
    expect(desktop).toEqual({ w: 640, h: 480, dpr: 2, mobile: false });
    expect(fitViewport({ w: 640, h: 480 }, desktop)).toEqual({ w: 640, h: 480 });

    const phone = previewSize({ w: 640, h: 422 }, true, 1);
    expect(phone).toEqual({ w: 390, h: 844, dpr: 1, mobile: true });
    expect(fitViewport({ w: 640, h: 422 }, phone)).toEqual({ w: 195, h: 422 });

    expect(parsePortInput("3000")).toBe(3000);
    expect(parsePortInput("0")).toBeNull();
    expect(parsePortInput("70000")).toBeNull();
    expect(reconnectDelayMs(1)).toBe(1000);
    expect(reconnectDelayMs(5)).toBe(15000);
  });
});
