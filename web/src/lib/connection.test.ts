import { describe, expect, it } from "vitest";
import { ago, connFacts, connPhase, connStatus, linkCause, NO_LINK, phaseExplanation, phaseTitle, phaseTone } from "./connection";

const now = 1_000_000;

describe("connPhase: what the pill says once the socket dropped", () => {
  it("online hides it; no network wins, then a restarting hub, then still trying / given up", () => {
    expect(connPhase("online", { ...NO_LINK, networkUp: false })).toBe("online");
    expect(connPhase("offline", { ...NO_LINK, networkUp: false, restarting: true })).toBe("no_network");
    expect(connPhase("connecting", { ...NO_LINK, restarting: true })).toBe("restarting");
    expect(connPhase("connecting", NO_LINK)).toBe("connecting");
    expect(connPhase("offline", NO_LINK)).toBe("unreachable");
  });

  it("titles and explanations like the app's", () => {
    expect(phaseTitle("no_network")).toBe("没有网络");
    expect(phaseTitle("restarting")).toBe("正在更新…");
    expect(phaseTitle("connecting")).toBe("连接中…");
    expect(phaseTitle("unreachable")).toBe("连接断开，正在重连…");
    expect(phaseExplanation("unreachable")).toContain("会一直自动重试");
  });
});

describe("connFacts", () => {
  it("the next try counts down, then 正在重试…; since when the page was last connected", () => {
    const link = { ...NO_LINK, nextTry: now + 4_200, lastOnline: now - 75_000 };
    expect(connFacts("unreachable", link, now)).toEqual(["5 秒后重试", "上次连上：1 分钟前"]);
    expect(connFacts("connecting", { ...link, nextTry: now - 10 }, now)).toEqual(["正在重试…", "上次连上：1 分钟前"]);
  });

  it("no network has no next try to promise; online says nothing; a page never connected has no 上次连上", () => {
    expect(connFacts("no_network", { ...NO_LINK, nextTry: now + 3_000, lastOnline: now - 5_000 }, now)).toEqual(["上次连上：5 秒前"]);
    expect(connFacts("online", { ...NO_LINK, nextTry: now + 3_000 }, now)).toEqual([]);
    expect(connFacts("connecting", { ...NO_LINK, nextTry: now + 1_000 }, now)).toEqual(["1 秒后重试"]);
  });

  it("ago: seconds, minutes, then the time of day", () => {
    expect(ago(now - 12_000, now)).toBe("12 秒前");
    expect(ago(now - 3 * 60_000, now)).toBe("3 分钟前");
    expect(ago(now - 2 * 3600_000, now)).toMatch(/\d{1,2}:\d{2}/);
  });

  it("ago: the time alone the same day, with the date once it was another day", () => {
    const evening = new Date(2026, 10, 5, 22, 30).getTime();
    expect(ago(new Date(2026, 10, 5, 14, 5).getTime(), evening)).toBe("14:05");
    expect(ago(new Date(2026, 10, 4, 14, 5).getTime(), evening)).toBe("11月4日 14:05");
  });
});

describe("the dot and the sidebar's footer follow the same phase as the pill", () => {
  it("phaseTone: red steady once given up, orange breathing (and marked busy for reduced motion) while trying or restarting, orange steady without network", () => {
    expect(phaseTone("unreachable")).toEqual({ color: "bg-red", breathing: false });
    expect(phaseTone("restarting")).toEqual({ color: "bg-orange busy-motion", breathing: true });
    expect(phaseTone("connecting")).toEqual({ color: "bg-orange busy-motion", breathing: true });
    expect(phaseTone("no_network")).toEqual({ color: "bg-orange", breathing: false });
    expect(phaseTone("online")).toEqual({ color: "bg-green", breathing: false });
  });

  it("connStatus: the computers online, else the pill's words for no network and a restart", () => {
    expect(connStatus("online", 2, 3)).toContain("2");
    expect(connStatus("no_network", 2, 3)).toBe("没有网络");
    expect(connStatus("restarting", 2, 3)).toBe("正在更新…");
    expect(connStatus("connecting", 0, 0)).not.toBe(connStatus("unreachable", 0, 0));
  });
});

describe("linkCause: why the hub is out of reach, from the probe after a failed attempt", () => {
  it("a sign-in layer's answer, or a 401 / 407 on the health route anyone may read, is an expired sign-in", () => {
    expect(linkCause("signin", false, 1)).toBe("signin");
    expect(linkCause(401, false, 1)).toBe("signin");
    expect(linkCause(407, true, 3)).toBe("signin");
  });

  it("a probe without an answer in time, a proxy's timeout answer, or a handshake past its deadline is a timeout", () => {
    expect(linkCause("timeout", false, 1)).toBe("timeout");
    for (const status of [408, 502, 504, 522, 524]) expect(linkCause(status, false, 3), String(status)).toBe("timeout");
    expect(linkCause(undefined, true, 1)).toBe("timeout");
    expect(linkCause("failed", true, 1)).toBe("timeout");
    expect(linkCause(200, true, 1)).toBe("timeout");
  });

  it("the hub answers its health check while the upgrade fails again: the real-time connection is the problem", () => {
    expect(linkCause(200, false, 1)).toBe("unknown"); // once is not yet a pattern
    expect(linkCause(200, false, 2)).toBe("handshake");
    expect(linkCause(200, true, 4)).toBe("handshake");
  });

  it("anything else stays the plain out of reach", () => {
    expect(linkCause("failed", false, 5)).toBe("unknown");
    expect(linkCause(503, false, 5)).toBe("unknown");
    expect(linkCause(404, false, 5)).toBe("unknown");
    expect(linkCause(undefined, false, 5)).toBe("unknown");
  });
});

describe("the cause in the pill's words", () => {
  it("names why while trying or given up, in plain words", () => {
    expect(phaseTitle("unreachable", "timeout")).toBe("连接超时");
    expect(phaseTitle("unreachable", "signin")).toBe("登录已过期");
    expect(phaseTitle("connecting", "handshake")).toBe("实时连接失败");
    expect(phaseTitle("unreachable", "unknown")).toBe("连接断开，正在重连…");
    expect(phaseExplanation("unreachable", "timeout")).toContain("网络太慢");
    expect(phaseExplanation("unreachable", "signin")).toContain("重新登录");
    expect(phaseExplanation("connecting", "handshake")).toContain("实时更新连不上");
    // what it runs on is no word for its owner, and a lost page stops no task
    for (const cause of ["timeout", "handshake", "unknown"] as const) expect(phaseExplanation("unreachable", cause)).not.toMatch(/hub|WebSocket|代理|隧道/);
    expect(phaseExplanation("unreachable")).toContain("任务在各台电脑上");
  });

  it("no network and a restarting hub keep their own words whatever the cause", () => {
    expect(phaseTitle("no_network", "timeout")).toBe("没有网络");
    expect(phaseTitle("restarting", "handshake")).toBe("正在更新…");
    expect(phaseExplanation("no_network", "signin")).toBe(phaseExplanation("no_network"));
    expect(phaseTitle("online", "timeout")).toBe(phaseTitle("online"));
  });
});
