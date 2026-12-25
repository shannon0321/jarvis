// @vitest-environment jsdom
// The words for a manager: its status line and the hub's refusals.
import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiError, errorText } from "./api";
import { DISPLAY_IDENTITY_KEY, resetManagerChoice, shownIdentity } from "./manager-choice";
import { currentRoster, loadRoster, resetRoster, setRoster, managerError, minutesLeft, statusLine, unsupported, validName, type Manager } from "./managers";

// The roster is read explicitly here. No socket subscription is needed.
vi.mock("./store", () => ({ onHubEvent: vi.fn() }));

const NOW = Date.parse("2026-11-05T12:00:00Z");
const m = (over: Partial<Manager>): Manager => ({ id: "m-1", name: "工作", online: false, ...over });

describe("助手", () => {

  it("状态：在线、离线多久前同步、安装中码还剩几分钟", () => {
    expect(statusLine(m({ online: true }), NOW)).toEqual({ text: "在线", tone: "green" });
    expect(statusLine(m({ last_seen: "2026-11-05T09:00:00Z" }), NOW)).toEqual({ text: "离线 · 最后同步于 3小时前", tone: "grey" });
    expect(statusLine(m({}), NOW).text).toBe("离线");
    expect(statusLine(m({ installing: "2026-11-05T12:06:30Z" }), NOW)).toEqual({ text: "安装中 · 码 7 分钟后过期", tone: "accent" });
    expect(statusLine(m({ installing: "2026-11-05T11:59:00Z" }), NOW).text).toBe("安装中 · 码已过期");
    expect(minutesLeft("2026-11-05T12:10:00.040Z", NOW)).toBe(10);
    expect(minutesLeft("2026-11-05T12:00:10Z", NOW)).toBe(1);
    expect(minutesLeft("not a time", NOW)).toBe(0);
  });

  it("名字 1 到 40 个字", () => {
    expect(validName("  ")).toBe(false);
    expect(validName("工作")).toBe(true);
    expect(validName("字".repeat(40))).toBe(true);
    expect(validName("字".repeat(41))).toBe(false);
  });

  it("hub 的拒绝说成大白话；没有名册的旧 hub 单独认出来", () => {
    const err = (status: number, code?: string) => new ApiError(status, "raw words", code ? { error: "raw words", code } : { error: "raw words" });
    expect(managerError(err(409, "default_manager"))).toBe("这是默认助手，先把别的设为默认再删除");
    expect(managerError(err(409, "builtin_manager"))).toBe("这是 hub 自己运行的助手，不能删除或换地方装");
    expect(managerError(err(404, "no_manager"))).toBe("这个助手已经不在了");
    expect(managerError(err(409, "installing"))).toBe("它还没装好，装好后才能改名或设为默认");
    expect(managerError(err(400))).toBe("名字要 1 到 40 个字");
    expect(managerError(err(403))).toBe("这台设备没有修改权限");
    // anything else is the shared explanation (#3849: a next step, the status and the hub's own words kept)
    expect(managerError(err(500))).toBe(errorText(err(500)));
    expect(managerError(err(500))).toContain("raw words");
    expect(unsupported(err(404))).toBe(true);
    expect(unsupported(err(404, "no_manager"))).toBe(false);
  });
});

describe("roster reads", () => {
  const reply = (count: number) => Response.json({
    default: "assistant",
    managers: [{ id: "assistant", name: "助手", online: true }, m({ online: true, inbox_needs_you: count })],
  });
  const work = () => currentRoster()?.managers.find((row) => row.id === "m-1")?.inbox_needs_you;

  afterEach(() => {
    vi.unstubAllGlobals();
    resetRoster();
    resetManagerChoice();
  });

  it("publishes the pending answer before one shared refresh for changes in flight", async () => {
    const read = vi.fn().mockResolvedValueOnce(reply(2)).mockResolvedValueOnce(reply(5));
    vi.stubGlobal("fetch", read);
    const first = loadRoster();
    const again = loadRoster();
    expect(loadRoster()).toBe(again);
    expect(read).toHaveBeenCalledExactlyOnceWith("/api/v1/managers", expect.anything());
    await first;
    expect(work()).toBe(2);
    await again;
    expect(work()).toBe(5);
    expect(read).toHaveBeenCalledTimes(2);
  });

  it("reads only once without a competing refresh", async () => {
    const read = vi.fn().mockResolvedValue(reply(2));
    vi.stubGlobal("fetch", read);
    await loadRoster();
    expect(read).toHaveBeenCalledTimes(1);
    expect(work()).toBe(2);
  });

  it("drops a queued refresh when reset before the first response", async () => {
    const read = vi.fn().mockResolvedValue(reply(2));
    vi.stubGlobal("fetch", read);
    const first = loadRoster();
    const queued = loadRoster();
    resetRoster();
    await Promise.all([first, queued]);
    expect(read).toHaveBeenCalledTimes(1);
  });

  it("keeps the remembered head through read failures except a genuinely unsupported roster", async () => {
    setRoster({ default: "assistant", managers: [{ id: "assistant", name: "助手", online: true }] });
    expect(shownIdentity()).toEqual({ id: "assistant", name: "助手" });
    resetRoster(); // a reload: no fresh roster, but the head identity remains

    const fail = async (error: ApiError) => {
      const read = vi.fn().mockRejectedValueOnce(error);
      vi.stubGlobal("fetch", read);
      await loadRoster();
      expect(read).toHaveBeenCalledTimes(1);
    };
    await fail(new ApiError(503, "unavailable", { error: "unavailable" }));
    expect(shownIdentity()).toEqual({ id: "assistant", name: "助手" });
    expect(localStorage.getItem(DISPLAY_IDENTITY_KEY)).not.toBeNull();

    resetRoster(); // cancel the temporary failure's retry without clearing the identity
    await fail(new ApiError(404, "gone", { error: "gone", code: "no_manager" }));
    expect(shownIdentity()).toEqual({ id: "assistant", name: "助手" });

    resetRoster();
    await fail(new ApiError(404, "not found", { error: "not found" }));
    expect(shownIdentity()).toBeNull();
    expect(localStorage.getItem(DISPLAY_IDENTITY_KEY)).toBeNull();
  });
});
